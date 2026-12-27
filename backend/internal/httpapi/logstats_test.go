package httpapi

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trick77/ship/kit/waittest"

	"github.com/trick77/smaug/internal/logdb"
	"github.com/trick77/smaug/internal/pattern"
	"github.com/trick77/smaug/internal/store"
)

var statsPaths = []string{"/api/v1/logs/histogram", "/api/v1/stats/apps", "/api/v1/stats/messages"}

// statsRead is one read of fakeCounts.
type statsRead struct {
	Start, End time.Time
	Step       time.Duration
	App        string
}

// fakeCounts is a log store that counts. A read that begins before start is one of the previous period.
type fakeCounts struct {
	t                  *testing.T
	start              time.Time
	buckets            []logdb.Bucket
	apps, prevApps     []logdb.AppStat
	msgs, prevMsgs     []logdb.PatternCount
	hits               []logdb.PatternBucket
	oldest             time.Time // the store's oldest line, zero without any
	oldestPattern      time.Time // the same of those with a pattern
	filters            []logdb.Filter
	hitIDs             [][]string
	reads              []statsRead
	err, prevErr, hErr error
	hitsErr            error
}

func (s *fakeCounts) bounded(ctx context.Context) {
	if _, ok := ctx.Deadline(); !ok {
		s.t.Error("a read of the log store without a deadline")
	}
}

func (s *fakeCounts) deps(d *Deps) {
	d.LogHistogram = func(_ context.Context, f logdb.Filter, step time.Duration) ([]logdb.Bucket, error) {
		s.filters = append(s.filters, f)
		s.reads = append(s.reads, statsRead{f.Start, f.End, step, f.App})
		return s.buckets, s.err
	}
	d.LogAppStats = func(_ context.Context, start, end time.Time, step time.Duration) ([]logdb.AppStat, error) {
		s.reads = append(s.reads, statsRead{start, end, step, ""})
		if start.Before(s.start) {
			return s.prevApps, errors.Join(s.err, s.prevErr)
		}
		return s.apps, s.err
	}
	d.PatternCounts = func(ctx context.Context, f logdb.Filter) ([]logdb.PatternCount, error) {
		s.bounded(ctx)
		s.filters = append(s.filters, f)
		s.reads = append(s.reads, statsRead{f.Start, f.End, 0, ""})
		if f.Start.Before(s.start) {
			return s.prevMsgs, errors.Join(s.err, s.prevErr)
		}
		return s.msgs, s.err
	}
	d.PatternHits = func(ctx context.Context, f logdb.Filter, ids []string, step time.Duration) ([]logdb.PatternBucket, error) {
		s.bounded(ctx)
		s.filters, s.hitIDs = append(s.filters, f), append(s.hitIDs, ids)
		s.reads = append(s.reads, statsRead{f.Start, f.End, step, ""})
		return s.hits, s.hitsErr
	}
	d.LogHasLines = func(ctx context.Context, start, end time.Time, field string) (bool, error) {
		s.bounded(ctx)
		s.reads = append(s.reads, statsRead{start, end, 0, cmp.Or(field, "any")})
		oldest := s.oldest
		if field == logdb.PatternField {
			oldest = s.oldestPattern
		}
		return !oldest.IsZero() && !oldest.Before(start) && oldest.Before(end), errors.Join(s.err, s.hErr)
	}
}

// The period before statsRange starts at prevStart; a store with a line at covered holds all of it.
var (
	prevStart = logStart.Add(-time.Hour)
	covered   = prevStart.Add(-1)
)

// statsFixture is a hub over a fakeCounts whose previous period lies before logStart.
func statsFixture(t *testing.T, change ...func(*Deps)) (*fixture, *fakeCounts) {
	t.Helper()
	s := &fakeCounts{t: t, start: logStart}
	return newFixture(t, append([]func(*Deps){s.deps}, change...)...), s
}

const statsRange = "?start=2026-12-24T09:00:00Z&end=2026-12-24T10:00:00Z"

func TestStepFor(t *testing.T) {
	for _, tc := range []struct {
		span time.Duration
		n    int
		want time.Duration
	}{
		{1, 60, time.Second}, {time.Minute, 60, time.Second}, {time.Minute + 1, 60, 5 * time.Second},
		{time.Hour, 60, time.Minute}, {time.Hour, 30, 2 * time.Minute}, {24 * time.Hour, 60, 30 * time.Minute},
		{24 * time.Hour, 30, time.Hour}, {7 * day, 60, 3 * time.Hour}, {7 * day, 30, 6 * time.Hour},
		{30 * day, 30, day}, {30*day + 1, 30, 2 * day}, {90 * day, 30, 3 * day}, {90 * day, 60, 2 * day},
		{maxStatsRange, 30, 1217 * day},
	} {
		got := stepFor(tc.span, tc.n)
		if got != tc.want {
			t.Errorf("stepFor(%s, %d) = %s, want %s", tc.span, tc.n, got, tc.want)
		}
	}
}

func TestStats_signedOut(t *testing.T) {
	fx, s := statsFixture(t)
	for _, path := range statsPaths {
		if rec := fx.do(http.MethodGet, path, ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s = %d, want 401", path, rec.Code)
		}
	}
	if len(s.reads) != 0 {
		t.Errorf("the store was asked: %v", s.reads)
	}
}

func TestStats_apiToken(t *testing.T) {
	fx, _ := statsFixture(t)
	c := fx.mint(t, "mac", 90)
	for _, path := range statsPaths {
		if code := fx.code(http.MethodGet, path, c.Secret); code != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", path, code)
		}
		if code := fx.code(http.MethodPost, path, c.Secret); code != http.StatusForbidden {
			t.Errorf("POST %s = %d, want 403", path, code)
		}
	}
}

// Without an end the range goes on to now, not to the day ahead that a search covers.
func TestStats_range(t *testing.T) {
	fx, s := statsFixture(t) // it is 10:00
	at := func(h, m int) time.Time { return time.Date(2026, 12, 24, h, m, 0, 0, time.UTC) }
	for query, want := range map[string][2]time.Time{
		"":                                  {at(9, 0), at(10, 0)},
		"end=":                              {at(9, 0), at(10, 0)},
		"since=90m":                         {at(8, 30), at(10, 0)},
		"start=2026-12-24T07:00:00Z":        {at(7, 0), at(10, 0)},
		"end=2026-12-24T09:00:00Z":          {at(8, 0), at(9, 0)},
		"end=2026-12-24T11:00:00Z":          {at(10, 0), at(11, 0)},
		strings.TrimPrefix(statsRange, "?"): {at(9, 0), at(10, 0)},
	} {
		for _, path := range statsPaths {
			s.reads = nil
			var got countedRange
			fx.admin(t, path+"?"+query, &got)
			n := maxStatsSteps
			if path == statsPaths[0] {
				n = maxHistogramSteps
			}
			step := stepFor(want[1].Sub(want[0]), n)
			if got != rangeOf(want[0], want[1], step) {
				t.Errorf("%s?%s: %+v, want %v in steps of %s", path, query, got, want, step)
			}
			if path == statsPaths[2] {
				step = 0 // it counts the whole range first
			}
			if r := s.reads[0]; !r.Start.Equal(want[0]) || !r.End.Equal(want[1]) || r.Step != step {
				t.Errorf("%s?%s: the store was asked for %v", path, query, r)
			}
		}
	}
}

func TestStats_badParams(t *testing.T) {
	fx, s := statsFixture(t)
	for _, path := range statsPaths {
		for query, want := range map[string]string{
			"since=1h&start=2026-12-24T09:00:00Z": "since excludes start and end",
			"since=7d":                            "since must be a duration such as 15m or 24h",
			"start=yesterday":                     "start must be an RFC 3339 time",
			"end=1766566800":                      "end must be an RFC 3339 time",
			"start=2026-12-24T09:00:00Z&end=2026-12-24T09:00:00Z": "start must be before end",
			// Not before now, though before the day ahead a search covers.
			"start=2026-12-24T10:00:00Z": "start must be before end",
			"start=1900-01-01T00:00:00Z": "start and end are more than 100 years apart",
			"start=0001-01-01T00:00:00Z": "start and end are more than 100 years apart",
			"x=%zz":                      "malformed query string",
		} {
			rec := fx.adminGet(path + "?" + query)
			if rec.Code != http.StatusBadRequest || rec.Body.String() != `{"error":"`+want+`"}`+"\n" {
				t.Errorf("%s?%s = %d %s, want 400 %s", path, query, rec.Code, rec.Body, want)
			}
		}
	}
	long := strings.Repeat("x", maxExactBytes/2+1)
	for path, queries := range map[string][]string{
		statsPaths[0]: {"level=loud", "muted=x", "stream=stdin", "field=x", "field=_time%3Dx", "app=" + long, "host=" + long + long,
			"ownapp=%ff", "ownapp=" + long, "ownapp=" + long[1:] + "&host=h", "ownapp=" + long[1:] + "&app=a", "ownapp=" + long[1:] + "&field=a%3D",
			"q=" + strings.Repeat("x", maxSearchBytes+1)},
		statsPaths[2]: {"limit=0", "limit=101", "limit=x", "app=" + long},
	} {
		for _, query := range queries {
			rec := fx.adminGet(path + "?" + query)
			if rec.Code != http.StatusBadRequest || !strings.HasPrefix(rec.Body.String(), `{"error":"`) {
				t.Errorf("%s?%.40s = %d %s, want 400", path, query, rec.Code, rec.Body)
			}
		}
	}
	if len(s.reads) != 0 {
		t.Errorf("the store was asked: %v", s.reads)
	}
}

func TestStats_unavailable(t *testing.T) {
	none := newFixture(t)
	for _, path := range statsPaths {
		rec := none.adminGet(path)
		if rec.Code != http.StatusServiceUnavailable || rec.Body.String() != `{"error":"no log store"}`+"\n" {
			t.Errorf("%s without a store = %d %s", path, rec.Code, rec.Body)
		}
	}
	var hubLog bytes.Buffer
	fx, s := statsFixture(t, func(d *Deps) { d.Log = slog.New(slog.NewTextHandler(&hubLog, nil)) })
	broken := func(name string, paths ...string) {
		t.Helper()
		for _, path := range paths {
			hubLog.Reset()
			rec := fx.adminGet(path + statsRange)
			if rec.Code != http.StatusServiceUnavailable || rec.Body.String() != `{"error":"log store unavailable"}`+"\n" {
				t.Errorf("%s: %s = %d %s", name, path, rec.Code, rec.Body)
			}
			if !strings.Contains(hubLog.String(), "level=WARN") || !strings.Contains(hubLog.String(), "s3cret") {
				t.Errorf("%s: %s: the store's error is not in the hub's log: %s", name, path, hubLog.String())
			}
		}
	}
	down := errors.New("status 400: s3cret")
	s.err = down
	broken("every read", statsPaths...)
	s.err, s.prevErr, s.oldest, s.oldestPattern = nil, down, covered, covered
	broken("the previous period", statsPaths[1:]...)
	s.prevErr, s.hErr = nil, down
	broken("the look for lines", statsPaths[1:]...)
	s.hErr, s.hitsErr = nil, down
	fx.message(t, s, "p", 1, 0)
	broken("the steps", statsPaths[2])
}

func TestStats_timeout(t *testing.T) {
	ended := make(chan error, 1)
	block := func(ctx context.Context) error {
		<-ctx.Done()
		ended <- ctx.Err()
		return ctx.Err()
	}
	fx, _ := statsFixture(t, func(d *Deps) {
		d.LogQueryTimeout = time.Millisecond
		d.LogHistogram = func(ctx context.Context, _ logdb.Filter, _ time.Duration) ([]logdb.Bucket, error) {
			return nil, block(ctx)
		}
		d.LogAppStats = func(ctx context.Context, _, _ time.Time, _ time.Duration) ([]logdb.AppStat, error) {
			return nil, block(ctx)
		}
		d.PatternCounts = func(ctx context.Context, _ logdb.Filter) ([]logdb.PatternCount, error) {
			return nil, block(ctx)
		}
	})
	for _, path := range statsPaths {
		answer := make(chan int, 1)
		go func() { answer <- fx.adminGet(path).Code }()
		if err := waittest.Recv(t, "the read to be cancelled", ended); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s: the read ended with %v", path, err)
		}
		if code := waittest.Recv(t, "the answer", answer); code != http.StatusServiceUnavailable {
			t.Errorf("%s = %d, want 503", path, code)
		}
	}
}

func TestLogHistogram_filter(t *testing.T) {
	fx, s := statsFixture(t)
	q := url.Values{"start": {"2026-12-24T09:00:00Z"}, "end": {"2026-12-24T10:00:00Z"}, "q": {" Two  words"},
		"app": {"a&b"}, "host": {"h"}, "container": {"c"}, "stream": {"stderr"}, "level": {"error"},
		"field": {"labels.a=b=c", "x="}, "limit": {"0"}, "before": {"x"}} // the last two mean nothing here
	fx.admin(t, statsPaths[0]+"?"+q.Encode(), &logHistogram{})
	want := logdb.Filter{Start: logStart, End: logStart.Add(time.Hour), Terms: []string{"Two", "words"}, App: "a&b",
		Host: "h", Container: "c", Stream: "stderr", MinLevel: logdb.LevelError,
		Fields: []logdb.FieldFilter{{Name: "labels.a", Value: "b=c"}, {Name: "x"}}}
	got := s.filters[0]
	got.Limit = 0
	if !reflect.DeepEqual(got, want) {
		t.Errorf("filter = %+v, want %+v", got, want)
	}
	// Beside app, not instead of it, and up to the bound of the filters.
	own := strings.Repeat("x", maxExactBytes/2-1)
	fx.admin(t, statsPaths[0]+statsRange+"&app=a&ownapp="+own, &logHistogram{})
	if f := s.filters[1]; f.App != "a" || f.OwnApp != own {
		t.Errorf("app = %q, ownapp = %q", f.App, f.OwnApp)
	}
	for query, level := range map[string]logdb.Level{"": logdb.LevelWarn, "?level=all": logdb.LevelNone} {
		s.filters = nil
		if fx.admin(t, statsPaths[0]+query, &logHistogram{}); s.filters[0].MinLevel != level {
			t.Errorf("%q: level = %v, want %v", query, s.filters[0].MinLevel, level)
		}
	}
}

// The chart leaves out the lines the search does.
func TestLogHistogram_hideMuted(t *testing.T) {
	fx, s := statsFixture(t)
	fx.addPattern(t, store.Pattern{ID: "p1"})
	fx.addPattern(t, store.Pattern{ID: "p2"})
	fx.mute(t, "p1")
	for muted, want := range map[string][]string{"hide": {"p1"}, "": nil} {
		s.filters = nil
		fx.admin(t, statsPaths[0]+"?muted="+muted, &logHistogram{})
		if got := s.filters[0].NotPatterns; !slices.Equal(got, want) {
			t.Errorf("muted=%s: the store was asked to leave out %v, want %v", muted, got, want)
		}
	}
}

func TestLogHistogram_answer(t *testing.T) {
	const applied = `{"start":"2026-12-24T09:00:00Z","end":"2026-12-24T10:00:00Z","stepSeconds":60,"buckets":[`
	fx, s := statsFixture(t)
	if rec := fx.adminGet(statsPaths[0] + statsRange); rec.Body.String() != applied+"]}\n" {
		t.Errorf("no buckets: %s", rec.Body)
	}
	s.buckets = []logdb.Bucket{{Time: logStart.In(time.FixedZone("CET", 3600)), Counts: logdb.LevelCounts{1, 2, 3, 4, 5}}}
	want := applied + `{"time":"2026-12-24T09:00:00Z","error":5,"warn":4,"info":3,"debug":2,"none":1}]}` + "\n"
	if rec := fx.adminGet(statsPaths[0] + statsRange); rec.Body.String() != want {
		t.Errorf("answer = %s, want %s", rec.Body, want)
	}
}

// counted is an app with these lines in one bucket.
func counted(app string, counts logdb.LevelCounts) logdb.AppStat {
	return logdb.AppStat{App: app, Hosts: []string{"web1"}, Buckets: []logdb.Bucket{{Time: logStart, Counts: counts}}}
}

func TestAppStats_answer(t *testing.T) {
	const applied = `{"start":"2026-12-24T09:00:00Z","end":"2026-12-24T10:00:00Z","stepSeconds":120,`
	fx, s := statsFixture(t)
	if rec := fx.adminGet(statsPaths[1] + statsRange); rec.Body.String() != applied+`"previous":false,"apps":[]}`+"\n" {
		t.Errorf("no apps: %s", rec.Body)
	}
	s.oldest, s.reads = covered, nil
	if rec := fx.adminGet(statsPaths[1] + statsRange); rec.Body.String() != applied+`"previous":true,"apps":[]}`+"\n" {
		t.Errorf("no apps, the previous period covered: %s", rec.Body)
	}
	if want := []statsRead{{logStart, logStart.Add(time.Hour), 2 * time.Minute, ""}, {time.Time{}, prevStart, 0, "any"},
		{prevStart, logStart, time.Hour, ""}}; !reflect.DeepEqual(s.reads, want) {
		t.Errorf("reads = %v, want %v", s.reads, want)
	}
	flow := counted("flow", logdb.LevelCounts{1, 2, 3, 4, 5})
	flow.LastError = logStart.Add(1)
	flow.Buckets = append(flow.Buckets, logdb.Bucket{Time: logStart.Add(2 * time.Minute),
		Counts: logdb.LevelCounts{logdb.LevelError: 1}})
	s.apps = []logdb.AppStat{counted("postgres", logdb.LevelCounts{7}), flow}
	s.prevApps = []logdb.AppStat{counted("flow", logdb.LevelCounts{9, 9, 9, 9, 3}), counted("gone", logdb.LevelCounts{1})}
	want := applied + `"previous":true,"apps":[` +
		`{"app":"flow","hosts":["web1"],"raw":false,"lines":16,"errors":6,"warns":4,"prevErrors":3,` +
		`"lastError":"2026-12-24T09:00:00.000000001Z","buckets":[` +
		`{"time":"2026-12-24T09:00:00Z","errors":5,"warns":4,"lines":15},` +
		`{"time":"2026-12-24T09:02:00Z","errors":1,"warns":0,"lines":1}]},` +
		`{"app":"postgres","hosts":["web1"],"raw":true,"lines":7,"errors":0,"warns":0,"prevErrors":0,` +
		`"lastError":null,"buckets":[{"time":"2026-12-24T09:00:00Z","errors":0,"warns":0,"lines":7}]}]}` + "\n"
	if rec := fx.adminGet(statsPaths[1] + statsRange); rec.Body.String() != want {
		t.Errorf("answer =\n%swant\n%s", rec.Body, want)
	}
}

// A previous period collected only in part would make every app look louder: no comparison.
func TestAppStats_partlyCovered(t *testing.T) {
	fx, s := statsFixture(t)
	s.apps = []logdb.AppStat{counted("flow", logdb.LevelCounts{logdb.LevelError: 7})}
	s.prevApps = []logdb.AppStat{counted("flow", logdb.LevelCounts{logdb.LevelError: 1})}
	for oldest, want := range map[time.Time]bool{{}: false, prevStart.Add(time.Minute): false, prevStart: false,
		covered: true, prevStart.Add(-30 * day): true} {
		s.oldest = oldest
		var got appStats
		fx.admin(t, statsPaths[1]+statsRange, &got)
		if got.Previous != want || got.Apps[0].PrevErrors != map[bool]int{true: 1}[want] {
			t.Errorf("oldest line at %s: previous = %v, app = %+v, want %v", oldest, got.Previous, got.Apps[0], want)
		}
	}
}

func TestAppStats_order(t *testing.T) {
	fx, s := statsFixture(t)
	want := []string{"errors", "warns", "lines", "same a", "same b"}
	s.apps = []logdb.AppStat{counted("same b", logdb.LevelCounts{1}), counted("lines", logdb.LevelCounts{50}),
		counted("same a", logdb.LevelCounts{1}), counted("warns", logdb.LevelCounts{logdb.LevelWarn: 20}),
		counted("errors", logdb.LevelCounts{logdb.LevelError: 1})}
	var got appStats
	fx.admin(t, statsPaths[1]+statsRange, &got)
	var names []string
	for _, app := range got.Apps {
		names = append(names, app.App)
	}
	if !slices.Equal(names, want) {
		t.Errorf("order = %v, want %v", names, want)
	}
}

// lines are n lines of a pattern in the range, the first at its start.
func lines(id string, n int64, last time.Duration) logdb.PatternCount {
	return logdb.PatternCount{ID: id, Count: n, First: logStart, Last: logStart.Add(last)}
}

// message adds a warning of flow whose template is its id, with lines in the range.
func (fx *fixture) message(t *testing.T, s *fakeCounts, id string, n int64, last time.Duration) {
	t.Helper()
	fx.addPattern(t, store.Pattern{ID: id, App: "flow", Level: "warn", Template: id})
	s.msgs = append(s.msgs, lines(id, n, last))
}

// messages asks for the messages and returns their ids beside the answer.
func (fx *fixture) messages(t *testing.T, query string) (messageStats, []string) {
	t.Helper()
	var got messageStats
	fx.admin(t, statsPaths[2]+statsRange+query, &got)
	ids := []string{}
	for _, m := range got.Messages {
		ids = append(ids, m.ID)
	}
	return got, ids
}

func TestMessageStats_answer(t *testing.T) {
	const applied = `{"start":"2026-12-24T09:00:00Z","end":"2026-12-24T10:00:00Z","stepSeconds":120,`
	fx, s := statsFixture(t)
	want := applied + `"previous":false,"messages":[],"muted":0}` + "\n"
	if rec := fx.adminGet(statsPaths[2] + statsRange); rec.Body.String() != want {
		t.Errorf("no messages: %s", rec.Body)
	}
	if len(s.hitIDs) != 0 {
		t.Errorf("asked for the steps of nothing: %v", s.hitIDs)
	}
	fx.addPattern(t, store.Pattern{ID: "slow", App: "flow", Level: "warn", Template: "slow"})
	fx.addPattern(t, store.Pattern{ID: "job", App: "flow", Level: "error", Template: "job <*> failed"})
	s.msgs = []logdb.PatternCount{lines("job", 2, 1), lines("slow", 5000000000, 2)}
	s.prevMsgs = []logdb.PatternCount{lines("other", 4, 0), lines("slow", 1, 0)}
	s.hits = []logdb.PatternBucket{{ID: "job", Time: logStart.Add(58 * time.Minute), Count: 2},
		{ID: "slow", Time: logStart, Count: 4999999999}, {ID: "slow", Time: logStart.Add(4 * time.Minute), Count: 1}}
	s.oldestPattern, s.filters, s.reads = covered, nil, nil
	want = applied + `"previous":true,"messages":[` +
		`{"id":"slow","pattern":"slow","level":"warn","app":"flow","count":5000000000,"new":false,"firstSeen":null,` +
		`"lastSeen":"2026-12-24T09:00:00.000000002Z","buckets":[4999999999,0,1` + strings.Repeat(",0", 27) + `]},` +
		`{"id":"job","pattern":"job \u003c*\u003e failed","level":"error","app":"flow","count":2,"new":true,` +
		`"firstSeen":"2026-12-24T09:00:00Z","lastSeen":"2026-12-24T09:00:00.000000001Z","buckets":[` +
		strings.Repeat("0,", 29) + `2]}],"muted":0}` + "\n"
	if rec := fx.adminGet(statsPaths[2] + statsRange + "&app=flow"); rec.Body.String() != want {
		t.Errorf("answer =\n%swant\n%s", rec.Body, want)
	}
	reads := []statsRead{{logStart, fx.now, 0, ""}, {logStart, fx.now, 2 * time.Minute, ""},
		{time.Time{}, prevStart, 0, "pattern"}, {prevStart, logStart, 0, ""}}
	if !reflect.DeepEqual(s.reads, reads) {
		t.Errorf("reads = %v, want %v", s.reads, reads)
	}
	// Nothing but the range: the app and the level are the pattern's.
	in, before := logdb.Filter{Start: logStart, End: fx.now}, logdb.Filter{Start: prevStart, End: logStart}
	if !reflect.DeepEqual(s.filters, []logdb.Filter{in, in, before}) {
		t.Errorf("filters = %+v", s.filters)
	}
	if !reflect.DeepEqual(s.hitIDs, [][]string{{"slow", "job"}}) {
		t.Errorf("asked for the steps of %v", s.hitIDs)
	}
}

func TestMessageStats_filters(t *testing.T) {
	fx, s := statsFixture(t)
	for i, p := range []store.Pattern{
		{ID: "error", App: "flow", Level: "error"},
		{ID: "warn", App: "flow", Level: "warn"},
		{ID: "trakk", App: "trakk", Level: "warn"},
		{ID: "info", App: "flow", Level: "info"},
		{ID: "debug", App: "flow", Level: "debug"},
		{ID: "none", App: "flow", Raw: true},
		{ID: pattern.Overflow("flow"), App: "flow", Template: pattern.OverflowTemplate},
		{ID: "muted", App: "flow", Level: "error"},
	} {
		fx.addPattern(t, p)
		s.msgs = append(s.msgs, lines(p.ID, int64(10-i), 0))
	}
	fx.mute(t, "muted")
	fx.addPattern(t, store.Pattern{ID: "silent", App: "flow", Level: "error"}) // no line in the range
	s.msgs = append(s.msgs, lines("unknown", 99, 0))                           // no row in the database
	for query, want := range map[string][]string{
		"":           {"error", "warn", "trakk"},
		"&app=flow":  {"error", "warn"},
		"&app=trakk": {"trakk"},
		"&app=tra":   {},
	} {
		if _, ids := fx.messages(t, query); !slices.Equal(ids, want) {
			t.Errorf("%q: %v, want %v", query, ids, want)
		}
	}
}

// Only what would be listed counts as muted, whatever the limit.
func TestMessageStats_muted(t *testing.T) {
	fx, s := statsFixture(t)
	for _, p := range []store.Pattern{
		{ID: "error", App: "flow", Level: "error"},
		{ID: "warn", App: "flow", Level: "warn"},
		{ID: "info", App: "flow", Level: "info"},
		{ID: "none", App: "flow", Raw: true},
		{ID: "trakk", App: "trakk", Level: "warn"},
		{ID: "silent", App: "flow", Level: "error"}, // no line in the range
	} {
		fx.addPattern(t, p)
		fx.mute(t, p.ID)
		if p.ID != "silent" {
			s.msgs = append(s.msgs, lines(p.ID, 1, 0))
		}
	}
	fx.message(t, s, "loud", 1, 0)
	for query, want := range map[string]int{"": 3, "&limit=1": 3, "&app=flow": 2, "&app=trakk": 1, "&app=gone": 0} {
		if got, _ := fx.messages(t, query); got.Muted != want {
			t.Errorf("%q: %d muted, want %d", query, got.Muted, want)
		}
	}
}

// Unless a line with a pattern is older than the previous period there is nothing to compare with, even if the period
// has some or older lines have none: nothing is new, everything without one there has a first time.
func TestMessageStats_partlyCovered(t *testing.T) {
	fx, s := statsFixture(t)
	fx.message(t, s, "slow", 3, 2)
	s.prevMsgs = []logdb.PatternCount{lines("other", 1, 0)}
	s.oldest = prevStart.Add(-30 * day)
	for oldest, want := range map[time.Time]bool{{}: false, prevStart.Add(time.Minute): false, prevStart: false,
		covered: true, prevStart.Add(-30 * day): true} {
		s.oldestPattern = oldest
		got, _ := fx.messages(t, "")
		if m := got.Messages[0]; got.Previous != want || m.New != want || m.FirstSeen == nil ||
			*m.FirstSeen != logTime(logStart) {
			t.Errorf("oldest pattern at %s: previous = %v, message = %+v, want %v", oldest, got.Previous, m, want)
		}
	}
}

func TestMessageStats_orderAndLimit(t *testing.T) {
	fx, s := statsFixture(t)
	for i := range maxMessages {
		fx.message(t, s, fmt.Sprintf("z%03d", i), 1, 0)
	}
	fx.addPattern(t, store.Pattern{ID: "same2", Level: "warn", Template: "a"})
	fx.addPattern(t, store.Pattern{ID: "same1", Level: "error", Template: "a"})
	s.msgs = append(s.msgs, lines("same2", 1, 0), lines("same1", 1, 0))
	fx.message(t, s, "older", 2, 1)
	fx.message(t, s, "newer", 2, 2)
	fx.message(t, s, "most", 3, 0)
	for query, n := range map[string]int{"": defaultMessages, "&limit=1": 1, "&limit=100": maxMessages} {
		s.hitIDs = nil
		_, ids := fx.messages(t, query)
		first := []string{"most", "newer", "older", "same1", "same2", "z000"}
		if first = first[:min(n, len(first))]; len(ids) != n || !slices.Equal(ids[:len(first)], first) {
			t.Errorf("%q: %v, want %d from %v on", query, ids, n, first)
		}
		if !reflect.DeepEqual(s.hitIDs, [][]string{ids}) {
			t.Errorf("%q: asked for the steps of %v", query, s.hitIDs)
		}
	}
}

// A store that counts lines and no patterns, or the other way round, is not enough.
func TestMessageStats_noStore(t *testing.T) {
	for name, change := range map[string]func(*Deps){
		"counts": func(d *Deps) { d.PatternCounts = nil },
		"hits":   func(d *Deps) { d.PatternHits = nil },
		"lines":  func(d *Deps) { d.LogHasLines = nil },
	} {
		fx, _ := statsFixture(t, change)
		if rec := fx.adminGet(statsPaths[2]); rec.Code != http.StatusServiceUnavailable {
			t.Errorf("without %s = %d, want 503", name, rec.Code)
		}
	}
}
