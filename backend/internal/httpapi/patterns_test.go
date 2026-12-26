package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trick77/smaug/internal/logdb"
	"github.com/trick77/smaug/internal/store"
)

// fakeStats is the log store's counts per pattern.
type fakeStats struct {
	counts             []logdb.PatternCount
	buckets            []logdb.PatternBucket
	countsErr, hitsErr error

	filters []logdb.Filter // of both, in order
	hitIDs  [][]string
	step    time.Duration
}

func patternFixture(t *testing.T, change ...func(*Deps)) (*fixture, *fakeStats) {
	t.Helper()
	s := &fakeStats{}
	bounded := func(ctx context.Context) {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("a read of the log store without a deadline")
		}
	}
	wire := func(d *Deps) {
		d.PatternCounts = func(ctx context.Context, f logdb.Filter) ([]logdb.PatternCount, error) {
			bounded(ctx)
			s.filters = append(s.filters, f)
			return s.counts, s.countsErr
		}
		d.PatternHits = func(ctx context.Context, f logdb.Filter, ids []string, step time.Duration) ([]logdb.PatternBucket, error) {
			bounded(ctx)
			s.filters, s.hitIDs, s.step = append(s.filters, f), append(s.hitIDs, ids), step
			return s.buckets, s.hitsErr
		}
	}
	return newFixture(t, append([]func(*Deps){wire}, change...)...), s
}

// addPattern stores p, first seen long ago when it does not say.
func (fx *fixture) addPattern(t *testing.T, p store.Pattern) {
	t.Helper()
	if p.FirstSeen.IsZero() {
		p.FirstSeen = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	if err := fx.store.AddPatterns(t.Context(), []store.Pattern{p}); err != nil {
		t.Fatal(err)
	}
}

func (fx *fixture) mute(t *testing.T, id string) {
	t.Helper()
	if err := fx.store.SetPatternMuted(t.Context(), id, true, fx.now); err != nil {
		t.Fatal(err)
	}
}

// seen adds n lines of a pattern, the last at 9:30.
func (s *fakeStats) seen(id string, n int64) {
	s.counts = append(s.counts, logdb.PatternCount{ID: id, Count: n, Last: logStart.Add(30 * time.Minute)})
}

// patterns asks for the patterns and returns their ids beside the page.
func (fx *fixture) patterns(t *testing.T, query string) (patternPage, []string) {
	t.Helper()
	var p patternPage
	fx.admin(t, "/api/v1/patterns?"+query, &p)
	ids := []string{}
	for _, row := range p.Patterns {
		ids = append(ids, row.ID)
	}
	return p, ids
}

func TestPatterns_answer(t *testing.T) {
	fx, stats := patternFixture(t) // it is 10:00
	const applied = `"truncated":false,"start":"2026-12-24T09:00:00Z","end":"2026-12-24T10:00:00Z","level":"warn","step":"2m30s"}` + "\n"
	if rec := fx.adminGet("/api/v1/patterns"); rec.Body.String() != `{"patterns":[],`+applied {
		t.Errorf("no patterns: %s", rec.Body)
	}
	if len(stats.hitIDs) != 0 {
		t.Errorf("asked for the hits of nothing: %v", stats.hitIDs)
	}
	fx.addPattern(t, store.Pattern{ID: "p1", App: "pg", Raw: true, Template: "x <*>", FirstSeen: logStart})
	stats.seen("p1", 3)
	stats.seen("unknown", 9) // left out
	stats.filters = nil
	want := `{"patterns":[{"id":"p1","app":"pg","raw":true,"level":"","template":"x \u003c*\u003e",` +
		`"firstSeen":"2026-12-24T09:00:00Z","lastSeen":"2026-12-24T09:30:00Z","count":3,"new":true,"muted":false,` +
		`"hits":[0` + strings.Repeat(",0", hitSlots-1) + `]}],` + applied
	got := strings.NewReplacer("<", `\u003c`, ">", `\u003e`).Replace(fx.adminGet("/api/v1/patterns").Body.String())
	if got != want {
		t.Errorf("answer =\n%swant\n%s", got, want)
	}
	f := logdb.Filter{Start: logStart, End: fx.now} // no level: that is the hub's own rule
	if !reflect.DeepEqual(stats.filters, []logdb.Filter{f, f}) || !reflect.DeepEqual(stats.hitIDs, [][]string{{"p1"}}) ||
		stats.step != 150*time.Second {
		t.Errorf("the store was asked for %+v, hits of %v per %s", stats.filters, stats.hitIDs, stats.step)
	}
}

func TestPatterns_range(t *testing.T) {
	fx, _ := patternFixture(t)
	for query, want := range map[string]patternPage{
		"since=24h&level=all": {Start: "2026-12-23T10:00:00Z", End: "2026-12-24T10:00:00Z", Level: "all", Step: "1h0m0s"},
		"start=2026-12-24T04:00:00Z&level=error": {Start: "2026-12-24T04:00:00Z", End: "2026-12-24T10:00:00Z",
			Level: "error", Step: "15m0s"},
		"end=2026-12-24T08:00:00Z": {Start: "2026-12-24T07:00:00Z", End: "2026-12-24T08:00:00Z", Level: "warn", Step: "2m30s"},
		// Shorter than the slots are many.
		"start=2026-12-24T08:00:00Z&end=2026-12-24T08:00:00.000000001Z": {Start: "2026-12-24T08:00:00Z",
			End: "2026-12-24T08:00:00.000000001Z", Level: "warn", Step: "1ns"},
	} {
		want.Patterns = []patternRow{}
		if got, _ := fx.patterns(t, query); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, want %+v", query, got, want)
		}
	}
}

func TestPatterns_filters(t *testing.T) {
	fx, stats := patternFixture(t)
	recent := logStart.Add(time.Minute)
	for _, p := range []store.Pattern{
		{ID: "debug", App: "flow", Level: "debug"},
		{ID: "warn", App: "flow", Level: "warn"},
		{ID: "error", App: "flow", Level: "error", FirstSeen: recent},
		{ID: "none", App: "pg", Raw: true, FirstSeen: recent},
		{ID: "at-end", App: "flow", Level: "warn", FirstSeen: fx.now},
		{ID: "muted", App: "flow", Level: "warn", FirstSeen: recent},
		{ID: "muted-debug", App: "flow", Level: "debug"},
		{ID: "muted-silent", App: "flow", Level: "warn"},
		{ID: "muted-pg", App: "pg", Level: "warn"},
		{ID: "silent", App: "flow", Level: "error"},
	} {
		fx.addPattern(t, p)
		if strings.HasPrefix(p.ID, "muted") {
			fx.mute(t, p.ID)
		}
		if !strings.HasSuffix(p.ID, "silent") && p.ID != "muted-pg" {
			stats.seen(p.ID, 1)
		}
	}
	for query, want := range map[string][]string{
		"":                       {"at-end", "error", "muted", "none", "warn"},
		"show=all&level=warn":    {"at-end", "error", "muted", "none", "warn"},
		"level=error":            {"error", "none"},
		"level=all":              {"at-end", "debug", "error", "muted", "muted-debug", "none", "warn"},
		"show=new":               {"error", "none"},
		"show=muted":             {"muted", "muted-debug", "muted-pg", "muted-silent"},
		"show=muted&level=error": {"muted", "muted-debug", "muted-pg", "muted-silent"},
		"show=muted&app=flow":    {"muted", "muted-debug", "muted-silent"},
		"app=flow":               {"at-end", "error", "muted", "warn"},
		"app=pg":                 {"none"},
		"app=p":                  {},
		"show=new&app=pg":        {"none"},
		"show=new&app=flow":      {"error"},
	} {
		if _, ids := fx.patterns(t, query); !slices.Equal(slices.Sorted(slices.Values(ids)), want) {
			t.Errorf("%q: %v, want %v", query, ids, want)
		}
	}
	page, _ := fx.patterns(t, "show=muted")
	for _, p := range page.Patterns {
		if silent := p.ID == "muted-silent" || p.ID == "muted-pg"; !p.Muted || (p.LastSeen == nil) != silent || (p.Count == 0) != silent {
			t.Errorf("muted pattern %+v", p)
		}
	}

	// The lines of a one-off container do not hold their pattern's app.
	stats.filters = nil
	fx.patterns(t, "app=flow")
	for _, f := range stats.filters {
		if f.App != "" {
			t.Errorf("app=flow asked the store for %+v", f)
		}
	}
	if len(stats.filters) != 2 {
		t.Errorf("%d reads, want 2", len(stats.filters))
	}
}

func TestPatterns_order(t *testing.T) {
	fx, stats := patternFixture(t)
	for _, p := range []struct {
		id, template string
		first        time.Time
		count        int64
	}{
		{"few", "a", time.Time{}, 1},
		{"b", "same", time.Time{}, 5},
		{"a", "same", time.Time{}, 5},
		{"c", "early", time.Time{}, 5},
		{"new-few", "a", logStart, 1},
		{"new-many", "z", logStart, 2},
	} {
		fx.addPattern(t, store.Pattern{ID: p.id, Template: p.template, FirstSeen: p.first})
		stats.seen(p.id, p.count)
	}
	if _, ids := fx.patterns(t, ""); !slices.Equal(ids, []string{"new-many", "new-few", "c", "a", "b", "few"}) {
		t.Errorf("order = %v", ids)
	}
}

func TestPatterns_truncated(t *testing.T) {
	fx, stats := patternFixture(t)
	var want []string
	for i := range maxPatternRows + 1 {
		id := fmt.Sprintf("p%03d", i)
		fx.addPattern(t, store.Pattern{ID: id})
		stats.seen(id, int64(1000-i))
		if i < maxPatternRows {
			want = append(want, id)
		}
		if i < maxPatternRows-1 {
			continue
		}
		page, ids := fx.patterns(t, "")
		if !slices.Equal(ids, want) || page.Truncated != (i == maxPatternRows) {
			t.Errorf("of %d patterns %d, truncated %v", i+1, len(ids), page.Truncated)
		}
		if asked := stats.hitIDs[len(stats.hitIDs)-1]; !slices.Equal(asked, want) {
			t.Errorf("of %d patterns the hits of %d were asked for", i+1, len(asked))
		}
	}
}

// The store's steps begin at the range's start, also of one that is no whole hour.
func TestPatterns_hits(t *testing.T) {
	fx, stats := patternFixture(t)
	fx.addPattern(t, store.Pattern{ID: "p1"})
	fx.addPattern(t, store.Pattern{ID: "p2"})
	stats.seen("p1", 300)
	stats.seen("p2", 7)
	start := time.Date(2026, 12, 23, 9, 30, 0, 0, time.UTC)
	for i := range hitSlots {
		stats.buckets = append(stats.buckets, logdb.PatternBucket{ID: "p1", Count: int64(i + 1),
			Time: start.Add(time.Duration(i) * time.Hour)})
	}
	stats.buckets = append(stats.buckets, logdb.PatternBucket{ID: "p2", Time: start.Add(23 * time.Hour), Count: 7},
		logdb.PatternBucket{ID: "other", Time: start, Count: 1})
	page, _ := fx.patterns(t, "start=2026-12-23T09:30:00Z&end=2026-12-24T09:30:00Z")
	var p1, p2 [hitSlots]int64
	for i := range p1 {
		p1[i] = int64(i + 1)
	}
	p2[23] = 7
	if len(page.Patterns) != 2 || page.Patterns[0].Hits != p1 || page.Patterns[1].Hits != p2 {
		t.Errorf("hits = %+v, want %v and %v", page.Patterns, p1, p2)
	}

	// A bucket outside the slots counts in the nearest.
	stats.buckets = []logdb.PatternBucket{{ID: "p1", Time: start.Add(24 * time.Hour), Count: 2},
		{ID: "p1", Time: start.Add(-2 * time.Hour), Count: 3}}
	page, _ = fx.patterns(t, "start=2026-12-23T09:30:00Z&end=2026-12-24T09:30:00Z")
	if got := page.Patterns[0].Hits; got[0] != 3 || got[hitSlots-1] != 2 {
		t.Errorf("hits = %v, want 3 in the first and 2 in the last slot", got)
	}
}

func TestPatterns_badParams(t *testing.T) {
	fx, stats := patternFixture(t)
	for _, query := range []string{"show=x", "level=loud", "since=7d", "since=1h&start=2026-12-24T09:00:00Z", "start=x",
		"start=2026-12-24T10:00:00Z", "app=%zz", "app=" + strings.Repeat("x", maxExactBytes/2+1)} {
		rec := fx.adminGet("/api/v1/patterns?" + query)
		if rec.Code != http.StatusBadRequest || !strings.HasPrefix(rec.Body.String(), `{"error":"`) {
			t.Errorf("%s = %d %s, want 400", query, rec.Code, rec.Body)
		}
	}
	if len(stats.filters) != 0 {
		t.Errorf("the store was asked: %v", stats.filters)
	}
}

func TestPatterns_unavailable(t *testing.T) {
	const path = "/api/v1/patterns"
	down := errors.New("down")
	fx, stats := patternFixture(t)
	fx.addPattern(t, store.Pattern{ID: "p1"})
	stats.seen("p1", 1)
	for what, fail := range map[string]*error{"counts": &stats.countsErr, "hits": &stats.hitsErr} {
		*fail = down
		if rec := fx.adminGet(path); rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "log store unavailable") {
			t.Errorf("%s fail = %d %s, want 503", what, rec.Code, rec.Body)
		}
		*fail = nil
	}
	if rec := newFixture(t).adminGet(path); rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "no log store") {
		t.Errorf("without a log store = %d %s, want 503", rec.Code, rec.Body)
	}
	if err := fx.store.Close(); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{"", "?show=muted"} {
		if rec := fx.adminGet(path + query); rec.Code != http.StatusInternalServerError {
			t.Errorf("%s without the database = %d, want 500", query, rec.Code)
		}
	}
	if code := fx.code(http.MethodPut, path+"/p1/mute", adminToken); code != http.StatusInternalServerError {
		t.Errorf("mute without the database = %d, want 500", code)
	}
}

func TestPatterns_mute(t *testing.T) {
	fx, _ := patternFixture(t)
	const path = "/api/v1/patterns/p1/mute"
	fx.addPattern(t, store.Pattern{ID: "p1"})
	muted := func() []store.Pattern {
		t.Helper()
		ps, err := fx.store.MutedPatterns(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return ps
	}
	if code := fx.code(http.MethodPut, path, adminToken); code != http.StatusNoContent {
		t.Errorf("PUT = %d, want 204", code)
	}
	if ps := muted(); len(ps) != 1 || !ps[0].MutedAt.Equal(fx.now) {
		t.Errorf("muted = %+v, want p1 at %v", ps, fx.now)
	}
	if code := fx.code(http.MethodDelete, path, adminToken); code != http.StatusNoContent || len(muted()) != 0 {
		t.Errorf("DELETE = %d, %d muted", code, len(muted()))
	}
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		if code := fx.code(method, "/api/v1/patterns/nope/mute", adminToken); code != http.StatusNotFound {
			t.Errorf("%s of an unknown one = %d, want 404", method, code)
		}
		if rec := fx.do(method, path, ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s signed out = %d, want 401", method, rec.Code)
		}
	}
	for i := range store.MaxMutedPatterns {
		id := fmt.Sprintf("m%d", i)
		fx.addPattern(t, store.Pattern{ID: id})
		fx.mute(t, id)
	}
	rec := fx.do(http.MethodPut, path, "", "Authorization", "Bearer "+adminToken)
	if rec.Code != http.StatusConflict || rec.Body.String() != `{"error":"at most 300 patterns can be muted"}`+"\n" {
		t.Errorf("the 301st = %d %s, want 409", rec.Code, rec.Body)
	}
}

// An API token reads the patterns and changes none.
func TestPatterns_apiToken(t *testing.T) {
	fx, _ := patternFixture(t)
	fx.addPattern(t, store.Pattern{ID: "p1"})
	secret := fx.mint(t, "mac", 0).Secret
	if code := fx.code(http.MethodGet, "/api/v1/patterns", secret); code != http.StatusOK {
		t.Errorf("GET = %d, want 200", code)
	}
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		if code := fx.code(method, "/api/v1/patterns/p1/mute", secret); code != http.StatusForbidden {
			t.Errorf("%s = %d, want 403", method, code)
		}
	}
}
