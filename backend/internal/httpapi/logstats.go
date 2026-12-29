package httpapi

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/trick77/ship/kit/httpx"

	"github.com/trick77/smaug/internal/logdb"
)

const (
	// maxHistogramSteps and maxStatsSteps are how many steps a range is counted in at most.
	maxHistogramSteps = 60
	maxStatsSteps     = 30
	// defaultMessages and maxMessages are how many messages are answered without a limit asked for and at most.
	defaultMessages = 10
	maxMessages     = 100
	// maxStatsRange is the longest range counted: a time.Duration ends at 292 years, and the previous period must
	// fit too.
	maxStatsRange = 100 * 365 * day
	day           = 24 * time.Hour
)

// roundSteps are the steps to count in, ascending; above the last one whole days.
var roundSteps = []time.Duration{
	time.Second, 5 * time.Second, 10 * time.Second, 30 * time.Second,
	time.Minute, 2 * time.Minute, 5 * time.Minute, 10 * time.Minute, 15 * time.Minute, 30 * time.Minute,
	time.Hour, 2 * time.Hour, 3 * time.Hour, 6 * time.Hour, 12 * time.Hour, day,
}

// stepFor is the smallest round step that divides span into at most n.
func stepFor(span time.Duration, n int) time.Duration {
	for _, step := range roundSteps {
		if span <= step*time.Duration(n) {
			return step
		}
	}
	perDay := day * time.Duration(n)
	return (span + perDay - 1) / perDay * day
}

// countedRange is the range an answer is about, and the step its buckets have.
type countedRange struct {
	Start       string `json:"start"`
	End         string `json:"end"`
	StepSeconds int    `json:"stepSeconds"`
}

func rangeOf(start, end time.Time, step time.Duration) countedRange {
	return countedRange{Start: logTime(start), End: logTime(end), StepSeconds: int(step / time.Second)}
}

// logHistogram is GET /api/v1/logs/histogram's answer.
type logHistogram struct {
	countedRange
	Buckets []levelBucket `json:"buckets"`
}

type levelBucket struct {
	Time  string `json:"time"`
	Error int    `json:"error"`
	Warn  int    `json:"warn"`
	Info  int    `json:"info"`
	Debug int    `json:"debug"`
	None  int    `json:"none"` // without a known level
}

// appStats is GET /api/v1/stats/apps' answer, the app with the most errors first.
type appStats struct {
	countedRange
	// Previous says that the log store covers the period before the range, of the same length: see covers.
	Previous bool      `json:"previous"`
	Apps     []appStat `json:"apps"`
}

type appStat struct {
	App   string   `json:"app"`
	Hosts []string `json:"hosts"`
	// Raw says that none of the app's lines has a known level: its errors cannot be counted.
	Raw        bool        `json:"raw"`
	Lines      int         `json:"lines"`
	Errors     int         `json:"errors"`
	Warns      int         `json:"warns"`
	PrevErrors int         `json:"prevErrors"`
	LastError  *string     `json:"lastError"` // nil without one
	Buckets    []appBucket `json:"buckets"`
}

type appBucket struct {
	Time   string `json:"time"`
	Errors int    `json:"errors"`
	Warns  int    `json:"warns"`
	Lines  int    `json:"lines"`
}

// messageStats is GET /api/v1/stats/messages' answer, the most frequent message first.
type messageStats struct {
	countedRange
	// Previous is as in appStats, of the lines that have a pattern: older ones without say nothing about what is new.
	Previous bool          `json:"previous"`
	Messages []messageStat `json:"messages"`
	// Muted is how many more there would be, were they not muted.
	Muted int `json:"muted"`
}

// messageStat is a store.Pattern with its lines in the range.
type messageStat struct {
	ID      string `json:"id"`
	Pattern string `json:"pattern"` // the template
	Level   string `json:"level"`
	App     string `json:"app"`
	Count   int64  `json:"count"`
	// New says that it has no line in the period before, which the store covers.
	New       bool    `json:"new"`
	FirstSeen *string `json:"firstSeen"` // nil with a line in the period before
	LastSeen  string  `json:"lastSeen"`
	Buckets   []int64 `json:"buckets"`
}

func (a *api) getLogHistogram(w http.ResponseWriter, r *http.Request) {
	if a.d.LogHistogram == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "no log store")
		return
	}
	f, err := histogramFilter(r, a.d.Now())
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !a.widenPatterns(w, r, &f) {
		return
	}
	step := stepFor(f.End.Sub(f.Start), maxHistogramSteps)
	ctx, cancel := context.WithTimeout(r.Context(), a.d.LogQueryTimeout)
	defer cancel()
	buckets, err := a.d.LogHistogram(ctx, f, step)
	if err != nil {
		a.logStoreDown(w, r, err)
		return
	}
	answer := logHistogram{countedRange: rangeOf(f.Start, f.End, step), Buckets: make([]levelBucket, 0, len(buckets))}
	for _, b := range buckets {
		answer.Buckets = append(answer.Buckets, levelBucket{Time: logTime(b.Time), Error: b.Counts[logdb.LevelError],
			Warn: b.Counts[logdb.LevelWarn], Info: b.Counts[logdb.LevelInfo], Debug: b.Counts[logdb.LevelDebug],
			None: b.Counts[logdb.LevelNone]})
	}
	httpx.WriteJSON(w, http.StatusOK, answer)
}

func (a *api) getAppStats(w http.ResponseWriter, r *http.Request) {
	if a.d.LogAppStats == nil || a.d.LogHasLines == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "no log store")
		return
	}
	_, start, end, err := statsParams(r, a.d.Now())
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	read := func(start, end time.Time, step time.Duration) ([]logdb.AppStat, error) {
		ctx, cancel := context.WithTimeout(r.Context(), a.d.LogQueryTimeout)
		defer cancel()
		return a.d.LogAppStats(ctx, start, end, step)
	}
	span := end.Sub(start)
	step := stepFor(span, maxStatsSteps)
	apps, err := read(start, end, step)
	previous := false
	if err == nil {
		previous, err = a.covers(r.Context(), start.Add(-span), "")
	}
	var before []logdb.AppStat
	if err == nil && previous {
		before, err = read(start.Add(-span), start, span)
	}
	if err != nil {
		a.logStoreDown(w, r, err)
		return
	}
	prevErrors := map[string]int{}
	for _, app := range before {
		for _, b := range app.Buckets {
			prevErrors[app.App] += b.Counts[logdb.LevelError]
		}
	}
	answer := appStats{countedRange: rangeOf(start, end, step), Previous: previous,
		Apps: make([]appStat, 0, len(apps))}
	for _, app := range apps {
		answer.Apps = append(answer.Apps, toAppStat(app, prevErrors[app.App]))
	}
	slices.SortFunc(answer.Apps, func(a, b appStat) int {
		return cmp.Or(cmp.Compare(b.Errors, a.Errors), cmp.Compare(b.Warns, a.Warns), cmp.Compare(b.Lines, a.Lines),
			cmp.Compare(a.App, b.App))
	})
	httpx.WriteJSON(w, http.StatusOK, answer)
}

func toAppStat(app logdb.AppStat, prevErrors int) appStat {
	out := appStat{App: app.App, Hosts: append([]string{}, app.Hosts...), PrevErrors: prevErrors,
		Buckets: make([]appBucket, 0, len(app.Buckets))}
	unknown := 0
	for _, b := range app.Buckets {
		lines := 0
		for _, n := range b.Counts {
			lines += n
		}
		errs, warns := b.Counts[logdb.LevelError], b.Counts[logdb.LevelWarn]
		out.Buckets = append(out.Buckets, appBucket{Time: logTime(b.Time), Errors: errs, Warns: warns, Lines: lines})
		out.Errors += errs
		out.Warns += warns
		out.Lines += lines
		unknown += b.Counts[logdb.LevelNone]
	}
	out.Raw = unknown == out.Lines
	if !app.LastError.IsZero() {
		at := logTime(app.LastError)
		out.LastError = &at
	}
	return out
}

func (a *api) getMessageStats(w http.ResponseWriter, r *http.Request) {
	if a.d.PatternCounts == nil || a.d.PatternHits == nil || a.d.LogHasLines == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "no log store")
		return
	}
	q, start, end, err := statsParams(r, a.d.Now())
	var limit int
	if err == nil {
		limit, err = messagesParam(q)
	}
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Without the app, as in getPatterns.
	f := logdb.Filter{Start: start, End: end}
	list, err := a.patternCounts(r.Context(), f)
	if err != nil {
		a.logStoreDown(w, r, err)
		return
	}
	g, err := a.groups(r.Context())
	if err != nil {
		failed(w, r, err)
		return
	}
	counts := logdb.FoldCounts(list, g.groupOf)
	msgs, muted, err := a.topMessages(r.Context(), counts, q.Get("app"), limit)
	if err != nil {
		failed(w, r, err)
		return
	}
	span := end.Sub(start)
	step := stepFor(span, maxStatsSteps)
	err = a.addBuckets(r.Context(), f, msgs, g, step)
	previous := false
	if err == nil {
		previous, err = a.covers(r.Context(), start.Add(-span), logdb.PatternField)
	}
	list = nil
	if err == nil && previous {
		list, err = a.patternCounts(r.Context(), logdb.Filter{Start: start.Add(-span), End: start})
	}
	if err != nil {
		a.logStoreDown(w, r, err)
		return
	}
	before := logdb.FoldCounts(list, g.groupOf)
	for i := range msgs {
		m := &msgs[i]
		if _, seen := before[m.ID]; !seen {
			first := logTime(counts[m.ID].First)
			m.New, m.FirstSeen = previous, &first
		}
	}
	httpx.WriteJSON(w, http.StatusOK, messageStats{countedRange: rangeOf(start, end, step), Previous: previous,
		Messages: msgs, Muted: muted})
}

// topMessages is the limit most frequent warnings and errors among counts that are not muted, of app unless it is "",
// without Buckets, New and FirstSeen; never nil. muted is how many are left out for being muted. An id without a row
// in the database is left out.
func (a *api) topMessages(ctx context.Context, counts map[string]logdb.PatternCount, app string, limit int) (
	msgs []messageStat, muted int, err error,
) {
	ps, err := a.d.Store.Patterns(ctx, slices.Collect(maps.Keys(counts)))
	if err != nil {
		return nil, 0, err
	}
	msgs = []messageStat{}
	for _, p := range ps {
		level, _ := logdb.ParseLevel(p.Level)
		if level < logdb.LevelWarn || app != "" && p.App != app {
			continue
		}
		if p.MutedAt != nil {
			muted++
			continue
		}
		msgs = append(msgs, messageStat{ID: p.ID, Pattern: p.Template, Level: p.Level, App: p.App,
			Count: counts[p.ID].Count, LastSeen: logTime(counts[p.ID].Last)})
	}
	slices.SortFunc(msgs, func(a, b messageStat) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), counts[b.ID].Last.Compare(counts[a.ID].Last),
			cmp.Compare(a.Pattern, b.Pattern), cmp.Compare(a.ID, b.ID))
	})
	return msgs[:min(len(msgs), limit)], muted, nil
}

// addBuckets fills in the messages' Buckets, one per step of f's range, a group's with its members' lines.
func (a *api) addBuckets(ctx context.Context, f logdb.Filter, msgs []messageStat, g groups, step time.Duration) error {
	if len(msgs) == 0 {
		return nil
	}
	n := int((f.End.Sub(f.Start)-1)/step) + 1 // a last shorter one included
	ids, buckets := make([]string, len(msgs)), make(map[string][]int64, len(msgs))
	for i := range msgs {
		msgs[i].Buckets = make([]int64, n)
		ids[i], buckets[msgs[i].ID] = msgs[i].ID, msgs[i].Buckets
	}
	ctx, cancel := context.WithTimeout(ctx, a.d.LogQueryTimeout)
	defer cancel()
	for chunk := range slices.Chunk(g.lineIDs(ids), maxPatternRows) { // see there
		hits, err := a.d.PatternHits(ctx, f, chunk, step)
		if err != nil {
			return err
		}
		for _, h := range hits {
			of := buckets[g.owner(h.ID)]
			if i := int(h.Time.Sub(f.Start) / step); i >= 0 && i < len(of) {
				of[i] += h.Count
			}
		}
	}
	return nil
}

// covers reports whether the log store holds all that was logged from start on, unless field is "" of the lines with
// this field: any such line older than that proves it, as the store drops the oldest first. Lines after start prove
// nothing, collecting may have begun among them.
func (a *api) covers(ctx context.Context, start time.Time, field string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, a.d.LogQueryTimeout)
	defer cancel()
	return a.d.LogHasLines(ctx, time.Time{}, start, field)
}

// histogramFilter reads GET /api/v1/logs/histogram's parameters: logFilter's without those of a page.
func histogramFilter(r *http.Request, now time.Time) (logdb.Filter, error) {
	q, start, end, err := statsParams(r, now)
	if err != nil {
		return logdb.Filter{}, err
	}
	q.Del("limit")
	q.Del("before")
	f, _, err := logFilter(&http.Request{URL: &url.URL{RawQuery: q.Encode()}}, now)
	if err != nil {
		return f, err
	}
	f.Start, f.End = start, end
	return f, nil
}

// statsParams reads the query string and its range: logRange's, but one without an end goes on to now. A chart has no
// use for the hours ahead, and the previous period would be as long.
func statsParams(r *http.Request, now time.Time) (q url.Values, start, end time.Time, err error) {
	if q, err = url.ParseQuery(r.URL.RawQuery); err != nil {
		return q, start, end, errors.New("malformed query string")
	}
	if start, end, err = logRange(q, now, 0); err != nil {
		return q, start, end, err
	}
	if end.Sub(start) > maxStatsRange {
		return q, start, end, errors.New("start and end are more than 100 years apart")
	}
	return q, start, end, nil
}

// messagesParam reads GET /api/v1/stats/messages' limit and checks its app.
func messagesParam(q url.Values) (limit int, err error) {
	if 2*len(q.Get("app")) > maxExactBytes { // as in readPatternQuery
		return 0, fmt.Errorf("app is longer than %d bytes", maxExactBytes/2)
	}
	s := q.Get("limit")
	if s == "" {
		return defaultMessages, nil
	}
	if limit, err = strconv.Atoi(s); err != nil || limit < 1 || limit > maxMessages {
		return 0, fmt.Errorf("limit must be 1 to %d", maxMessages)
	}
	return limit, nil
}
