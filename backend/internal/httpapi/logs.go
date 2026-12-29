package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/trick77/ship/kit/httpx"
	"github.com/trick77/ship/kit/logging"

	"github.com/trick77/smaug/internal/agentwire"
	"github.com/trick77/smaug/internal/logdb"
	"github.com/trick77/smaug/internal/store"
)

const (
	// defaultLimit and maxLimit are how many lines a page has without a limit asked for and at most, more only when
	// its oldest timestamp has more.
	defaultLimit = 100
	maxLimit     = 500
	// defaultSince is how far back a search without a start goes.
	defaultSince = time.Hour
	// endAhead is how far after now a search without an end goes: ingest takes an app's timestamp up to a day ahead.
	endAhead = 24 * time.Hour
	// levelAll asks for lines of any level and without one.
	levelAll = "all"
	// maxSameTime is how many lines of one timestamp a page takes.
	maxSameTime = 1000
	// These bound the query a request makes the log store run. It refuses one above 16 KiB, and an escaped byte takes
	// up to 4: maxExactBytes is for app and ownapp (they go in twice), host, container and the field filters' names and
	// values together.
	maxSearchBytes  = 512
	maxSearchTerms  = 16
	maxFieldFilters = 16
	maxExactBytes   = 3 << 10
	// defaultLogQueryTimeout is Deps.LogQueryTimeout when unset.
	defaultLogQueryTimeout = 30 * time.Second
	// appsTimeout bounds the search for app names, which the answer can do without.
	appsTimeout = 5 * time.Second
)

// logLine is one line of a logPage.
type logLine struct {
	Time   string            `json:"time"`
	Msg    string            `json:"msg"`
	Level  string            `json:"level"` // "" without a known one
	Fields map[string]string `json:"fields"`
}

// logPage is GET /api/v1/logs' answer, newest line first.
type logPage struct {
	Lines []logLine `json:"lines"`
	// Patterns is the templates of the pattern ids in Lines and in the request's field filters, unknown ids left out.
	Patterns map[string]string `json:"patterns"`
	// Next is the "before" of the next page, nil on the last one.
	Next *string `json:"next"`
	// Truncated says that lines are missing: more than maxSameTime share the page's oldest timestamp.
	Truncated bool `json:"truncated"`
	// What was applied, defaults filled in. The next page needs the same Start and End.
	Start string `json:"start"`
	End   string `json:"end"`
	Level string `json:"level"`
	Limit int    `json:"limit"`
}

// logFacets is GET /api/v1/logs/facets' answer: who logged in the range.
type logFacets struct {
	// Apps is named as GET /api/v1/stats/apps names them. Null when finding them failed or took too long.
	Apps       []string `json:"apps"`
	Hosts      []string `json:"hosts"`
	Containers []string `json:"containers"`
}

func (a *api) getLogs(w http.ResponseWriter, r *http.Request) {
	if a.d.QueryLogs == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "no log store")
		return
	}
	f, end, err := logFilter(r, a.d.Now())
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	asked := patternsAsked(f)
	if !a.widenPatterns(w, r, &f) {
		return
	}
	recs, more, truncated, err := a.logPage(r.Context(), f)
	if err != nil {
		a.logStoreDown(w, r, err)
		return
	}
	templates, err := a.templates(r.Context(), asked, recs)
	if err != nil {
		failed(w, r, err)
		return
	}
	page := logPage{Lines: make([]logLine, 0, len(recs)), Patterns: templates, Truncated: truncated,
		Start: logTime(f.Start), End: logTime(end), Level: levelName(f.MinLevel), Limit: f.Limit}
	for _, rec := range recs {
		page.Lines = append(page.Lines, logLine{Time: logTime(rec.Time), Msg: rec.Msg,
			Level: logdb.LevelOf(rec.Fields["log.level"]).String(), Fields: rec.Fields})
	}
	if more {
		page.Next = &page.Lines[len(page.Lines)-1].Time
	}
	httpx.WriteJSON(w, http.StatusOK, page)
}

// patternsAsked is the pattern ids in f's field filters.
func patternsAsked(f logdb.Filter) (ids []string) {
	for _, ff := range f.Fields {
		if ff.Name == logdb.PatternField {
			ids = append(ids, ff.Value)
		}
	}
	return ids
}

// widenPatterns makes f's field filter for a group match its members' lines too, and leaves the muted patterns and
// their members out of f if r asks for that; false when it has answered with an error. Beyond maxGroupPatterns ids,
// or fewer when the rest of the query is long, the members first seen the longest ago are not named.
func (a *api) widenPatterns(w http.ResponseWriter, r *http.Request, f *logdb.Filter) bool {
	var muted []store.Pattern
	var err error
	switch r.URL.Query().Get("muted") { // logFilter has refused a malformed query
	case "":
	case "hide":
		muted, err = a.d.Store.MutedPatterns(r.Context())
	default:
		httpx.WriteError(w, http.StatusBadRequest, "muted must be hide")
		return false
	}
	var group string
	if asked := patternsAsked(*f); err == nil && len(asked) > 0 {
		var ps []store.Pattern
		ps, err = a.d.Store.Patterns(r.Context(), asked)
		// One is enough: no line belongs to two groups, any other filter for a pattern stays as it is.
		if i := slices.IndexFunc(ps, func(p store.Pattern) bool { return p.GroupedAt != nil }); i >= 0 {
			group = ps[i].ID
		}
	}
	var members []store.Member
	if err == nil && (group != "" || len(muted) > 0) {
		members, err = a.d.Store.GroupMembers(r.Context())
	}
	if err != nil {
		failed(w, r, err)
		return false
	}

	if group != "" {
		f.Fields = slices.DeleteFunc(f.Fields, func(ff logdb.FieldFilter) bool {
			return ff == logdb.FieldFilter{Name: logdb.PatternField, Value: group}
		})
	}
	// At least one: without the group's own id the search would find the lines of all patterns.
	left := max(min(logdb.PatternRoom(*f), maxGroupPatterns), 1)
	name := func(list *[]string, id string) {
		if left > 0 {
			*list = append(*list, id)
			left--
		}
	}
	if group != "" {
		name(&f.Patterns, group)
	}
	hidden := make(map[string]bool, len(muted))
	for _, p := range muted {
		hidden[p.ID] = true
		name(&f.NotPatterns, p.ID)
	}
	for _, m := range members {
		if m.GroupID == group {
			name(&f.Patterns, m.ID)
		}
		if hidden[m.GroupID] {
			name(&f.NotPatterns, m.ID)
		}
	}
	return true
}

// templates is the template of each pattern id in recs and asked, never nil.
func (a *api) templates(ctx context.Context, asked []string, recs []logdb.Record) (map[string]string, error) {
	out := map[string]string{}
	ids := asked
	for _, rec := range recs {
		if id := rec.Fields[logdb.PatternField]; id != "" {
			ids = append(ids, id)
		}
	}
	ps, err := a.d.Store.Patterns(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, p := range ps {
		out[p.ID] = p.Template
	}
	return out, nil
}

// logPage reads f's newest lines. more reports that older ones may follow, before the last one's time. For that a page
// never ends inside a timestamp: the next one, asking for strictly older lines, would skip the rest of it.
func (a *api) logPage(ctx context.Context, f logdb.Filter) (recs []logdb.Record, more, truncated bool, err error) {
	recs, err = a.queryLogs(ctx, f)
	if err != nil || len(recs) < f.Limit {
		return recs, false, false, err
	}
	oldest := recs[len(recs)-1].Time
	f.Start, f.End, f.Limit = oldest, oldest.Add(time.Nanosecond), maxSameTime+1
	same, err := a.queryLogs(ctx, f)
	if err != nil {
		return nil, false, false, err
	}
	if len(same) > maxSameTime {
		same, truncated = same[:maxSameTime], true
	}
	newer := len(recs)
	for newer > 0 && recs[newer-1].Time.Equal(oldest) {
		newer--
	}
	if len(same) == 0 { // the store dropped them in between, by retention
		same = recs[newer:]
	}
	return append(recs[:newer:newer], same...), true, truncated, nil
}

func (a *api) queryLogs(ctx context.Context, f logdb.Filter) ([]logdb.Record, error) {
	ctx, cancel := context.WithTimeout(ctx, a.d.LogQueryTimeout)
	defer cancel()
	return a.d.QueryLogs(ctx, f)
}

func (a *api) getLogFacets(w http.ResponseWriter, r *http.Request) {
	if a.d.LogStreamValues == nil || a.d.LogAppNames == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "no log store")
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "malformed query string")
		return
	}
	start, end, err := logRange(q, a.d.Now(), endAhead)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	values := func(timeout time.Duration, read func(context.Context) ([]string, error)) ([]string, error) {
		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()
		v, err := read(ctx)
		if err != nil {
			return nil, err
		}
		return append([]string{}, v...), nil // not null in the answer
	}
	stream := func(field string) ([]string, error) {
		return values(a.d.LogQueryTimeout, func(ctx context.Context) ([]string, error) {
			return a.d.LogStreamValues(ctx, field, start, end)
		})
	}
	var facets logFacets
	if facets.Hosts, err = stream("host"); err == nil {
		facets.Containers, err = stream("container")
	}
	if err != nil {
		a.logStoreDown(w, r, err)
		return
	}
	// A scan of the range, unlike the two from the index: too slow a one must not cost their answer.
	facets.Apps, err = values(min(a.d.LogQueryTimeout, appsTimeout), func(ctx context.Context) ([]string, error) {
		return a.d.LogAppNames(ctx, start, end)
	})
	if err != nil {
		a.d.Log.WarnContext(r.Context(), "app names not read", logging.Err(err))
	}
	httpx.WriteJSON(w, http.StatusOK, facets)
}

// logStoreDown answers 503. err stays in the hub's log: it may quote the query and the store's answer.
func (a *api) logStoreDown(w http.ResponseWriter, r *http.Request, err error) {
	a.d.Log.WarnContext(r.Context(), "logs not read", logging.Err(err))
	httpx.WriteError(w, http.StatusServiceUnavailable, "log store unavailable")
}

func logTime(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

// logFilter reads GET /api/v1/logs' parameters. end is the range's, f.End the page's. Its errors are for the caller.
func logFilter(r *http.Request, now time.Time) (f logdb.Filter, end time.Time, err error) {
	// Not URL.Query, which drops a malformed pair: a filter lost that way shows lines nobody asked for.
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return f, end, errors.New("malformed query string")
	}
	f = logdb.Filter{App: q.Get("app"), OwnApp: q.Get("ownapp"), Host: q.Get("host"), Container: q.Get("container"),
		Stream: q.Get("stream")}
	if f.Start, end, err = logRange(q, now, endAhead); err != nil {
		return f, end, err
	}
	f.End = end
	if q.Get("before") != "" {
		before, err := timeParam(q, "before")
		if err != nil {
			return f, end, err
		}
		if before.Before(f.Start) || before.After(end) {
			return f, end, errors.New("before is outside start and end")
		}
		f.End = before
	}
	if len(q.Get("q")) > maxSearchBytes {
		return f, end, fmt.Errorf("q is longer than %d bytes", maxSearchBytes)
	}
	if f.Terms = strings.Fields(q.Get("q")); len(f.Terms) > maxSearchTerms {
		return f, end, fmt.Errorf("q has more than %d words", maxSearchTerms)
	}
	switch f.Stream {
	case "", agentwire.StreamStdout, agentwire.StreamStderr, agentwire.StreamJournal:
	default:
		return f, end, errors.New("stream must be stdout, stderr or journal")
	}
	if f.MinLevel, err = levelParam(q.Get("level")); err != nil {
		return f, end, err
	}
	if f.Limit, err = limitParam(q.Get("limit")); err != nil {
		return f, end, err
	}
	if f.Fields, err = fieldFilters(q["field"]); err != nil {
		return f, end, err
	}
	if !utf8.ValidString(f.OwnApp) {
		return f, end, errors.New("ownapp is not UTF-8")
	}
	size := 2*(len(f.App)+len(f.OwnApp)) + len(f.Host) + len(f.Container)
	for _, ff := range f.Fields {
		size += len(ff.Name) + len(ff.Value)
	}
	if size > maxExactBytes {
		return f, end, fmt.Errorf("app and ownapp (counted twice), host, container and field are longer than %d bytes together",
			maxExactBytes)
	}
	return f, end, nil
}

// levelName is how an answer names the lowest level applied, levelParam's reverse.
func levelName(l logdb.Level) string {
	if l == logdb.LevelNone {
		return levelAll
	}
	return l.String()
}

// levelParam is the lowest level asked for: warn when none is named, LevelNone (any line) for "all".
func levelParam(name string) (logdb.Level, error) {
	switch name {
	case "":
		return logdb.LevelWarn, nil
	case levelAll:
		return logdb.LevelNone, nil
	}
	l, ok := logdb.ParseLevel(name)
	if !ok {
		return l, errors.New("level must be debug, info, warn, error or all")
	}
	return l, nil
}

func limitParam(s string) (int, error) {
	if s == "" {
		return defaultLimit, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > maxLimit {
		return 0, fmt.Errorf("limit must be 1 to %d", maxLimit)
	}
	return n, nil
}

// fieldFilters reads the "field" parameters, each name=value.
func fieldFilters(params []string) ([]logdb.FieldFilter, error) {
	if len(params) > maxFieldFilters {
		return nil, fmt.Errorf("more than %d field filters", maxFieldFilters)
	}
	var out []logdb.FieldFilter
	for _, p := range params {
		name, value, ok := strings.Cut(p, "=")
		if !ok || name == "" {
			return nil, errors.New("field must be name=value")
		}
		if !logdb.Filterable(name) {
			return nil, fmt.Errorf("cannot filter by field %q", name)
		}
		out = append(out, logdb.FieldFilter{Name: name, Value: value})
	}
	return out, nil
}

// logRange reads the range: since, or start and end. Without a start it begins defaultSince before the end asked for,
// else before now; without an end it goes on to ahead after now.
func logRange(q url.Values, now time.Time, ahead time.Duration) (start, end time.Time, err error) {
	hasStart, hasEnd := q.Get("start") != "", q.Get("end") != ""
	start, end = now.Add(-defaultSince), now.Add(ahead)
	if s := q.Get("since"); s != "" {
		if hasStart || hasEnd {
			return start, end, errors.New("since excludes start and end")
		}
		d, err := time.ParseDuration(s)
		if err != nil || d <= 0 {
			return start, end, errors.New("since must be a duration such as 15m or 24h")
		}
		return now.Add(-d), end, nil
	}
	if hasEnd {
		if end, err = timeParam(q, "end"); err != nil {
			return start, end, err
		}
		start = end.Add(-defaultSince)
	}
	if hasStart {
		if start, err = timeParam(q, "start"); err != nil {
			return start, end, err
		}
	}
	if !start.Before(end) {
		return start, end, errors.New("start must be before end")
	}
	return start, end, nil
}

func timeParam(q url.Values, name string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339, q.Get(name)) // accepts a fraction too
	if err != nil {
		return t, fmt.Errorf("%s must be an RFC 3339 time", name)
	}
	return t, nil
}
