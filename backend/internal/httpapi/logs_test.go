package httpapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trick77/ship/kit/waittest"

	"github.com/trick77/smaug/internal/logdb"
	"github.com/trick77/smaug/internal/store"
)

var logStart = time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)

// fakeLogs is a log store in memory. It applies a filter's range, host and limit.
type fakeLogs struct {
	recs []logdb.Record
	got  []logdb.Filter
	err  error
}

func (l *fakeLogs) query(_ context.Context, f logdb.Filter) ([]logdb.Record, error) {
	l.got = append(l.got, f)
	if l.err != nil {
		return nil, l.err
	}
	var out []logdb.Record
	for _, r := range l.recs {
		if !r.Time.Before(f.Start) && r.Time.Before(f.End) && (f.Host == "" || r.Fields["host"] == f.Host) {
			out = append(out, r)
		}
	}
	slices.SortStableFunc(out, func(a, b logdb.Record) int { return b.Time.Compare(a.Time) })
	return out[:min(len(out), f.Limit)], nil
}

func (l *fakeLogs) add(at time.Time, msg string) {
	l.recs = append(l.recs, logdb.Record{Time: at, Msg: msg, Fields: map[string]string{"host": "web1"}})
}

func logFixture(t *testing.T, change ...func(*Deps)) (*fixture, *fakeLogs) {
	t.Helper()
	logs := &fakeLogs{}
	wire := func(d *Deps) {
		d.QueryLogs = logs.query
		d.LogStreamValues = func(context.Context, string, time.Time, time.Time) ([]string, error) { return nil, logs.err }
		d.LogAppNames = func(context.Context, time.Time, time.Time) ([]string, error) { return nil, logs.err }
	}
	return newFixture(t, append([]func(*Deps){wire}, change...)...), logs
}

// logsPath is GET /api/v1/logs over [9:00, 10:00) with more parameters, name, value pairs.
func logsPath(more ...string) string {
	q := url.Values{"start": {"2026-12-24T09:00:00Z"}, "end": {"2026-12-24T10:00:00Z"}}
	for i := 0; i+1 < len(more); i += 2 {
		q.Add(more[i], more[i+1])
	}
	return "/api/v1/logs?" + q.Encode()
}

func (fx *fixture) adminGet(path string) *httptest.ResponseRecorder {
	return fx.do(http.MethodGet, path, "", "Authorization", "Bearer "+adminToken)
}

func TestLogs_signedOut(t *testing.T) {
	fx, logs := logFixture(t)
	for _, path := range []string{logsPath(), "/api/v1/logs/facets"} {
		if rec := fx.do(http.MethodGet, path, ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s = %d, want 401", path, rec.Code)
		}
	}
	if len(logs.got) != 0 {
		t.Errorf("the store was asked: %v", logs.got)
	}
}

func TestLogs_params(t *testing.T) {
	fx, logs := logFixture(t)
	const at = "2026-12-24T09:30:00.000000001Z"
	fx.admin(t, logsPath("q", "  Two \t words ", "app", "a", "limit", "7", "host", "h", "container", "c", "stream", "stderr", "level", "warn",
		"field", "labels.a=b=c", "field", "x=", "before", at), &logPage{})
	want := logdb.Filter{Start: logStart, End: logStart.Add(30*time.Minute + 1), Terms: []string{"Two", "words"},
		App: "a", Host: "h", Container: "c", Stream: "stderr", MinLevel: logdb.LevelWarn,
		Fields: []logdb.FieldFilter{{Name: "labels.a", Value: "b=c"}, {Name: "x"}}, Limit: 7}
	if len(logs.got) != 1 || !reflect.DeepEqual(logs.got[0], want) {
		t.Errorf("filter = %+v, want %+v", logs.got, want)
	}
	// ownapp beside app, up to the bound of the filters.
	own := strings.Repeat("x", maxExactBytes/2-1)
	fx.admin(t, logsPath("app", "a", "ownapp", own), &logPage{})
	if f := logs.got[1]; f.App != "a" || f.OwnApp != own {
		t.Errorf("app = %q, ownapp = %q", f.App, f.OwnApp)
	}
	// Both ends of the range are a valid "before": a page may end on the range's first line.
	for _, before := range []string{"2026-12-24T09:00:00Z", "2026-12-24T10:00:00Z"} {
		fx.admin(t, logsPath("before", before), &logPage{})
	}
}

func TestLogs_streamParam(t *testing.T) {
	fx, logs := logFixture(t)
	for i, stream := range []string{"stdout", "stderr", "journal"} {
		fx.admin(t, logsPath("stream", stream), &logPage{})
		if len(logs.got) != i+1 || logs.got[i].Stream != stream {
			t.Fatalf("stream=%s: the store was asked for %+v", stream, logs.got)
		}
	}
	rec := fx.adminGet(logsPath("stream", "x"))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "stdout, stderr or journal") {
		t.Errorf("stream=x = %d %s, want 400 with the three names", rec.Code, rec.Body)
	}
}

// The answer says what was applied: a caller that named nothing must see that quieter lines were left out.
func TestLogs_defaults(t *testing.T) {
	fx, logs := logFixture(t) // it is 10:00
	const hourAgo, tomorrow = "2026-12-24T09:00:00Z", "2026-12-25T10:00:00Z"
	for query, want := range map[string]logPage{
		"":                 {Start: hourAgo, End: tomorrow, Level: "warn", Limit: 100},
		"level=&limit=":    {Start: hourAgo, End: tomorrow, Level: "warn", Limit: 100},
		"level=all":        {Start: hourAgo, End: tomorrow, Level: "all", Limit: 100},
		"level=debug":      {Start: hourAgo, End: tomorrow, Level: "debug", Limit: 100},
		"limit=500":        {Start: hourAgo, End: tomorrow, Level: "warn", Limit: 500},
		"since=90m":        {Start: "2026-12-24T08:30:00Z", End: tomorrow, Level: "warn", Limit: 100},
		"start=" + hourAgo: {Start: hourAgo, End: tomorrow, Level: "warn", Limit: 100},
		"end=" + hourAgo:   {Start: "2026-12-24T08:00:00Z", End: hourAgo, Level: "warn", Limit: 100},
		// The range stays the whole one on a later page.
		"before=2026-12-24T09:30:00Z": {Start: hourAgo, End: tomorrow, Level: "warn", Limit: 100},
	} {
		logs.got = nil
		var got logPage
		fx.admin(t, "/api/v1/logs?"+query, &got)
		want.Lines, want.Patterns = []logLine{}, map[string]string{}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%q: answer = %+v, want %+v", query, got, want)
		}
		f := logs.got[0]
		level := "all"
		if f.MinLevel > logdb.LevelNone {
			level = f.MinLevel.String()
		}
		if logTime(f.Start) != want.Start || level != want.Level || f.Limit != want.Limit {
			t.Errorf("%q: the store was asked for %+v", query, f)
		}
	}
}

func TestLogs_badParams(t *testing.T) {
	fx, logs := logFixture(t)
	const start, end = "start=2026-12-24T09:00:00Z", "end=2026-12-24T10:00:00Z"
	many := func(n int, name, value string) []string { return slices.Repeat([]string{name, value}, n) }
	for name, path := range map[string]string{
		"since and start":  "/api/v1/logs?since=1h&" + start,
		"since and end":    "/api/v1/logs?since=1h&" + end,
		"since in days":    "/api/v1/logs?since=7d",
		"since negative":   "/api/v1/logs?since=-1h",
		"limit 0":          logsPath("limit", "0"),
		"limit too high":   logsPath("limit", "501"),
		"limit no number":  logsPath("limit", "x"),
		"app too long":     logsPath("app", strings.Repeat("x", maxExactBytes/2+1)),
		"ownapp too long":  logsPath("ownapp", strings.Repeat("x", maxExactBytes/2+1)),
		"both apps":        logsPath("ownapp", strings.Repeat("x", maxExactBytes/2), "app", "a"),
		"ownapp no UTF-8":  logsPath("ownapp", "a\xff"),
		"start no time":    "/api/v1/logs?start=yesterday&" + end,
		"end no time":      "/api/v1/logs?end=1766566800&" + start,
		"empty range":      "/api/v1/logs?" + start + "&end=2026-12-24T09:00:00Z",
		"reversed range":   "/api/v1/logs?" + start + "&end=2026-12-24T08:00:00Z",
		"malformed query":  logsPath() + "&host=%zz",
		"before no time":   logsPath("before", "x"),
		"before too early": logsPath("before", "2026-12-24T08:59:59.999999999Z"),
		"before too late":  logsPath("before", "2026-12-24T10:00:00.000000001Z"),
		"stream":           logsPath("stream", "stdin"),
		"level":            logsPath("level", "loud"),
		"muted":            logsPath("muted", "x"),
		"q too long":       logsPath("q", strings.Repeat("x", maxSearchBytes+1)),
		"q too many words": logsPath("q", strings.Repeat("x ", maxSearchTerms+1)),
		"field no value":   logsPath("field", "x"),
		"field no name":    logsPath("field", "=x"),
		"field of store":   logsPath("field", "_time=x"),
		"field wildcard":   logsPath("field", "lab*=x"),
		"too many fields":  logsPath(many(maxFieldFilters+1, "field", "a=b")...),
		"filters too long": logsPath("host", strings.Repeat("x", maxExactBytes), "field", "a="),
		"facets reversed":  "/api/v1/logs/facets?" + start + "&end=2026-12-24T08:00:00Z",
		"facets malformed": "/api/v1/logs/facets?" + start + "&" + end + "&x=%zz",
	} {
		rec := fx.adminGet(path)
		if rec.Code != http.StatusBadRequest || !strings.HasPrefix(rec.Body.String(), `{"error":"`) {
			t.Errorf("%s = %d %s, want 400", name, rec.Code, rec.Body)
		}
	}
	if len(logs.got) != 0 {
		t.Errorf("the store was asked: %v", logs.got)
	}
	// At the limits all is well.
	fx.admin(t, logsPath(append(many(maxFieldFilters, "field", "a=b"), "q", strings.Repeat("x ", maxSearchTerms))...),
		&logPage{})
}

func TestLogs_unavailable(t *testing.T) {
	const facets = "/api/v1/logs/facets?start=2026-12-24T09:00:00Z&end=2026-12-24T10:00:00Z"
	none := newFixture(t)
	var hubLog bytes.Buffer
	broken, logs := logFixture(t, func(d *Deps) { d.Log = slog.New(slog.NewTextHandler(&hubLog, nil)) })
	logs.err = errors.New("status 400: cannot parse s3cret")
	for _, path := range []string{logsPath(), facets} {
		if rec := none.adminGet(path); rec.Code != http.StatusServiceUnavailable {
			t.Errorf("%s without a reader = %d, want 503", path, rec.Code)
		}
		hubLog.Reset()
		rec := broken.adminGet(path)
		if rec.Code != http.StatusServiceUnavailable || rec.Body.String() != `{"error":"log store unavailable"}`+"\n" {
			t.Errorf("%s with a broken store = %d %s", path, rec.Code, rec.Body)
		}
		if !strings.Contains(hubLog.String(), "level=WARN") || !strings.Contains(hubLog.String(), "s3cret") {
			t.Errorf("%s: the store's error is not in the hub's log: %s", path, hubLog.String())
		}
	}
}

// The second read of a page, for the rest of its oldest timestamp, fails like the first.
func TestLogs_secondReadFails(t *testing.T) {
	logs := &fakeLogs{}
	for i := range defaultLimit {
		logs.add(logStart.Add(time.Duration(i)), "m")
	}
	fx := newFixture(t, func(d *Deps) {
		d.QueryLogs = func(ctx context.Context, f logdb.Filter) ([]logdb.Record, error) {
			recs, err := logs.query(ctx, f)
			logs.err = errors.New("down")
			return recs, err
		}
	})
	if rec := fx.adminGet(logsPath()); rec.Code != http.StatusServiceUnavailable || len(logs.got) != 2 {
		t.Errorf("answer = %d after %d reads, want 503 after 2", rec.Code, len(logs.got))
	}
}

func TestLogs_timeout(t *testing.T) {
	ended := make(chan error, 3)
	block := func(ctx context.Context) error {
		<-ctx.Done()
		ended <- ctx.Err()
		return ctx.Err()
	}
	fx := newFixture(t, func(d *Deps) {
		d.LogQueryTimeout = time.Millisecond
		d.QueryLogs = func(ctx context.Context, _ logdb.Filter) ([]logdb.Record, error) { return nil, block(ctx) }
		d.LogStreamValues = func(ctx context.Context, _ string, _, _ time.Time) ([]string, error) {
			return nil, block(ctx)
		}
		d.LogAppNames = func(ctx context.Context, _, _ time.Time) ([]string, error) { return nil, block(ctx) }
	})
	for _, path := range []string{logsPath(), "/api/v1/logs/facets?start=2026-12-24T09:00:00Z&end=2026-12-24T10:00:00Z"} {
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

func TestLogs_answer(t *testing.T) {
	const applied = `"start":"2026-12-24T09:00:00Z","end":"2026-12-24T10:00:00Z","level":"warn","limit":100}` + "\n"
	fx, logs := logFixture(t)
	if rec := fx.adminGet(logsPath()); rec.Body.String() != `{"lines":[],"patterns":{},"next":null,"truncated":false,`+applied {
		t.Errorf("no lines: %s", rec.Body)
	}
	cet := time.FixedZone("CET", 3600)
	logs.recs = []logdb.Record{
		{Time: logStart.Add(2*time.Second + 1).In(cet), Msg: "b", Fields: map[string]string{"log.level": "WARNING"}},
		{Time: logStart, Msg: "a", Fields: map[string]string{"format": "raw"}},
	}
	want := `{"lines":[` +
		`{"time":"2026-12-24T09:00:02.000000001Z","msg":"b","level":"warn","fields":{"log.level":"WARNING"}},` +
		`{"time":"2026-12-24T09:00:00Z","msg":"a","level":"","fields":{"format":"raw"}}],` +
		`"patterns":{},"next":null,"truncated":false,` + applied
	if rec := fx.adminGet(logsPath()); rec.Body.String() != want {
		t.Errorf("answer =\n%swant\n%s", rec.Body, want)
	}
}

// Both reads of a page leave the muted patterns out, or the second would bring them back.
func TestLogs_hideMuted(t *testing.T) {
	fx, logs := logFixture(t)
	fx.addPattern(t, store.Pattern{ID: "p1"})
	fx.addPattern(t, store.Pattern{ID: "p2"})
	fx.addPattern(t, store.Pattern{ID: "p3"})
	fx.mute(t, "p1")
	fx.mute(t, "p3")
	for i := range defaultLimit {
		logs.add(logStart.Add(time.Duration(i)), "m")
	}
	for muted, want := range map[string][]string{"hide": {"p1", "p3"}, "": nil} {
		logs.got = nil
		fx.admin(t, logsPath("muted", muted), &logPage{})
		if len(logs.got) != 2 {
			t.Fatalf("muted=%s: %d reads, want 2", muted, len(logs.got))
		}
		for _, f := range logs.got {
			if !slices.Equal(f.NotPatterns, want) {
				t.Errorf("muted=%s: the store was asked to leave out %v, want %v", muted, f.NotPatterns, want)
			}
		}
	}
}

func TestLogs_patternTemplates(t *testing.T) {
	fx, logs := logFixture(t)
	for _, id := range []string{"p1", "p2", "p3"} {
		fx.addPattern(t, store.Pattern{ID: id, Template: "<*> " + id})
	}
	for i, id := range []string{"p1", "p1", "gone"} {
		logs.add(logStart.Add(time.Duration(i)), "m")
		logs.recs[i].Fields[logdb.PatternField] = id
	}
	var p logPage
	fx.admin(t, logsPath(), &p)
	if want := map[string]string{"p1": "<*> p1"}; !reflect.DeepEqual(p.Patterns, want) {
		t.Errorf("patterns = %v, want %v", p.Patterns, want)
	}
	// The one filtered by is named even without a line.
	logs.recs = nil
	p = logPage{}
	fx.admin(t, logsPath("field", "pattern=p2", "field", "labels.id=p3"), &p)
	if want := map[string]string{"p2": "<*> p2"}; !reflect.DeepEqual(p.Patterns, want) {
		t.Errorf("patterns = %v, want %v", p.Patterns, want)
	}
}

func TestLogs_databaseDown(t *testing.T) {
	fx, _ := logFixture(t)
	if err := fx.store.Close(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{logsPath("muted", "hide"), logsPath("field", "pattern=p1")} {
		if rec := fx.adminGet(path); rec.Code != http.StatusInternalServerError {
			t.Errorf("%s = %d, want 500", path, rec.Code)
		}
	}
}

func TestLogFacets(t *testing.T) {
	const path = "/api/v1/logs/facets?start=2026-12-24T09:00:00Z&end=2026-12-24T10:00:00Z"
	fx, _ := logFixture(t)
	if rec := fx.adminGet(path); rec.Body.String() != `{"apps":[],"hosts":[],"containers":[]}`+"\n" {
		t.Errorf("no values: %s", rec.Body)
	}
	fx, _ = logFixture(t, func(d *Deps) {
		d.LogStreamValues = func(_ context.Context, field string, start, end time.Time) ([]string, error) {
			if !start.Equal(logStart) || !end.Equal(logStart.Add(time.Hour)) {
				t.Errorf("range = %s to %s", start, end)
			}
			return []string{field + "1", field + "2"}, nil
		}
		d.LogAppNames = func(_ context.Context, start, end time.Time) ([]string, error) {
			if !start.Equal(logStart) || !end.Equal(logStart.Add(time.Hour)) {
				t.Errorf("the apps' range = %s to %s", start, end)
			}
			return []string{"docker.service", "flow"}, nil
		}
	})
	want := `{"apps":["docker.service","flow"],"hosts":["host1","host2"],"containers":["container1","container2"]}` + "\n"
	if rec := fx.adminGet(path); rec.Body.String() != want {
		t.Errorf("facets = %s, want %s", rec.Body, want)
	}
}

// The app names need a scan: when that fails, hosts and containers are answered all the same.
func TestLogFacets_withoutApps(t *testing.T) {
	for says, read := range map[string]func(context.Context) error{
		"broken":                         func(context.Context) error { return errors.New("broken") },
		context.DeadlineExceeded.Error(): func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() },
	} {
		var hubLog bytes.Buffer
		fx, _ := logFixture(t, func(d *Deps) {
			d.Log = slog.New(slog.NewTextHandler(&hubLog, nil))
			d.LogQueryTimeout = time.Millisecond // the fake hosts and containers do not look at it
			d.LogAppNames = func(ctx context.Context, _, _ time.Time) ([]string, error) { return nil, read(ctx) }
		})
		rec := fx.adminGet("/api/v1/logs/facets")
		if rec.Code != http.StatusOK || rec.Body.String() != `{"apps":null,"hosts":[],"containers":[]}`+"\n" {
			t.Errorf("%s: facets = %d %s", says, rec.Code, rec.Body)
		}
		if !strings.Contains(hubLog.String(), "level=WARN") || !strings.Contains(hubLog.String(), says) {
			t.Errorf("%s: the failure is not in the hub's log: %s", says, hubLog.String())
		}
	}
}

// walk reads all pages, newest first, and runs between after each that has a next one.
func (fx *fixture) walk(t *testing.T, limit string, between func()) (pages []logPage, msgs []string) {
	t.Helper()
	path := logsPath("limit", limit)
	for len(pages) < 10 {
		var p logPage
		fx.admin(t, path, &p)
		pages = append(pages, p)
		for _, l := range p.Lines {
			msgs = append(msgs, l.Msg)
		}
		if p.Next == nil {
			return pages, msgs
		}
		between()
		path = logsPath("limit", limit, "before", *p.Next)
	}
	t.Fatal("the pages do not end")
	return nil, nil
}

// 250 lines, the 191st to the 220th newest share one timestamp: the first page would end inside it.
func TestLogs_paging(t *testing.T) {
	fx, logs := logFixture(t)
	var want []string
	same := logStart.Add(30 * time.Minute)
	for i := range 250 {
		at := same
		switch {
		case i < 190:
			at = same.Add(time.Duration(190 - i)) // ns apart
		case i >= 220:
			at = same.Add(time.Duration(219 - i))
		}
		msg := fmt.Sprintf("line %03d", i)
		logs.add(at, msg)
		want = append(want, msg)
	}
	pages, got := fx.walk(t, "200", func() {
		// Lines that arrive while someone reads on, newer than the page just read.
		logs.add(logStart.Add(59*time.Minute), "late")
		logs.add(same.Add(time.Nanosecond), "late")
	})
	if !slices.Equal(got, want) {
		t.Errorf("%d lines, want each of the %d once and in order: %v", len(got), len(want), got)
	}
	if len(pages) != 2 || len(pages[0].Lines) != 220 || *pages[0].Next != logTime(same) {
		t.Errorf("%d pages, the first with %d lines, want 2 and 220", len(pages), len(pages[0].Lines))
	}
	for _, p := range pages {
		if p.Truncated {
			t.Error("a page is truncated")
		}
	}
}

// Exactly one full page: the store cannot say that it was all, so an empty page follows.
func TestLogs_fullPage(t *testing.T) {
	fx, logs := logFixture(t)
	for i := range defaultLimit {
		logs.add(logStart.Add(time.Duration(i)), "m")
	}
	if pages, got := fx.walk(t, "", func() {}); len(got) != defaultLimit || len(pages) != 2 {
		t.Errorf("%d lines on %d pages, want %d on 2", len(got), len(pages), defaultLimit)
	}
}

func TestLogs_truncated(t *testing.T) {
	for _, n := range []int{maxSameTime, maxSameTime + 1} {
		fx, logs := logFixture(t)
		at := logStart.Add(time.Minute)
		logs.add(at.Add(1), "newer")
		for range n {
			logs.add(at, "same")
		}
		logs.add(at.Add(-1), "older")
		var p logPage
		fx.admin(t, logsPath(), &p)
		if len(p.Lines) != 1+maxSameTime || p.Truncated != (n > maxSameTime) || p.Next == nil {
			t.Fatalf("%d at once: %d lines, truncated %v, next %v", n, len(p.Lines), p.Truncated, p.Next)
		}
		var rest logPage
		if fx.admin(t, logsPath("before", *p.Next), &rest); len(rest.Lines) != 1 || rest.Lines[0].Msg != "older" {
			t.Errorf("%d at once: the next page is %+v", n, rest)
		}
	}
}

// Retention may drop a page's oldest lines between its two reads: they stay on the page, which has read them.
func TestLogs_droppedBetweenReads(t *testing.T) {
	logs := &fakeLogs{}
	for i := range defaultLimit {
		logs.add(logStart.Add(time.Duration(i)), "m")
	}
	fx := newFixture(t, func(d *Deps) {
		d.QueryLogs = func(ctx context.Context, f logdb.Filter) ([]logdb.Record, error) {
			recs, err := logs.query(ctx, f)
			logs.recs = nil
			return recs, err
		}
	})
	var p logPage
	if fx.admin(t, logsPath(), &p); len(p.Lines) != defaultLimit || p.Next == nil {
		t.Errorf("%d lines, next %v, want %d and one", len(p.Lines), p.Next, defaultLimit)
	}
}
