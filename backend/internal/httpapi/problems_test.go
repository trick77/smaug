package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/trick77/smaug/internal/logdb"
	"github.com/trick77/smaug/internal/store"
)

const problemsPath = "/api/v1/problems"

// fakeLatest is the log store's newest lines.
type fakeLatest struct {
	lines  []logdb.PatternLine
	err    error
	filter logdb.Filter
	asked  [][]string
}

func problemFixture(t *testing.T) (*fixture, *fakeStats, *fakeLatest) {
	t.Helper()
	l := &fakeLatest{}
	fx, s := patternFixture(t, func(d *Deps) {
		d.PatternLatest = func(ctx context.Context, f logdb.Filter, ids []string) ([]logdb.PatternLine, error) {
			if _, ok := ctx.Deadline(); !ok {
				t.Error("a read of the log store without a deadline")
			}
			l.filter, l.asked = f, append(l.asked, ids)
			return l.lines, l.err
		}
	})
	return fx, s, l
}

func (fx *fixture) setState(id, state, token string) *httptest.ResponseRecorder {
	return fx.do(http.MethodPut, problemsPath+"/"+id+"/state", `{"state":"`+state+`"}`, "Authorization", "Bearer "+token,
		"Content-Type", "application/json")
}

func (fx *fixture) mustSet(t *testing.T, id, state string) {
	t.Helper()
	if rec := fx.setState(id, state, adminToken); rec.Code != http.StatusNoContent {
		t.Fatalf("%s to %s = %d %s", id, state, rec.Code, rec.Body)
	}
}

func rowIDs(rows []*problemRow) []string {
	ids := []string{}
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	return ids
}

func TestProblems_lists(t *testing.T) {
	fx, stats, _ := problemFixture(t)
	at := func(age time.Duration) time.Time { return fx.now.Add(-age) }
	for _, p := range []store.Pattern{
		{ID: "warn", Level: "warn", FirstSeen: at(time.Hour)},
		{ID: "old-error", Level: "error", FirstSeen: at(48 * time.Hour)}, // no line today: still undecided
		{ID: "error", Level: "error", FirstSeen: at(2 * time.Hour)},
		{ID: "info", Level: "info"},
		{ID: "known", Level: "warn", KnownAt: &fx.now},
		{ID: "known-more", Level: "error", KnownAt: &fx.now},
		{ID: "known-quiet", Level: "error", KnownAt: &fx.now},
		{ID: "none", FirstSeen: at(3 * time.Hour)},
		{ID: "none-known", KnownAt: &fx.now, FirstSeen: at(time.Hour)}, // must not go under
		{ID: "none-quiet"},
		{ID: "none-done"},
		{ID: "done", Level: "error"},
		{ID: "ignored", Level: "error"},
		{ID: "ignored-info", Level: "info"},
	} {
		fx.addPattern(t, p)
		if !strings.HasSuffix(p.ID, "quiet") && p.ID != "old-error" {
			stats.seen(p.ID, 1)
		}
	}
	stats.seen("known-more", 5)
	stats.counts = slices.DeleteFunc(stats.counts, func(c logdb.PatternCount) bool { return c.ID == "known-more" && c.Count == 1 })
	stats.seen("unknown", 7)
	fx.mustSet(t, "done", "done")
	fx.mustSet(t, "none-done", "done")
	fx.mustSet(t, "ignored", "ignored")
	fx.now = fx.now.Add(time.Minute)
	fx.mustSet(t, "ignored-info", "ignored")

	var page problemPage
	fx.admin(t, problemsPath, &page)
	for name, tc := range map[string]struct {
		got  []*problemRow
		want []string
	}{
		"new":     {page.New, []string{"error", "old-error", "warn"}},
		"known":   {page.Known, []string{"known-more", "known"}},
		"noLevel": {page.NoLevel, []string{"none-known", "none"}},
		"ignored": {page.Ignored, []string{"ignored-info", "ignored"}},
	} {
		if got := rowIDs(tc.got); !slices.Equal(got, tc.want) {
			t.Errorf("%s = %v, want %v", name, got, tc.want)
		}
	}
	if page.Asked != nil || page.Truncated {
		t.Errorf("asked %+v, truncated %v", page.Asked, page.Truncated)
	}
	var count struct{ New int }
	if fx.admin(t, problemsPath+"/count", &count); count.New != 3 {
		t.Errorf("count = %d, want 3", count.New)
	}

	// The one asked for is there in every state, and nothing is for an unknown one.
	for id, want := range map[string]store.PatternState{"done": store.StateDone, "known-quiet": store.StateKnown,
		"error": store.StateNew, "ignored": store.StateIgnored} {
		var page problemPage
		if fx.admin(t, problemsPath+"?id="+id, &page); page.Asked == nil || page.Asked.ID != id || page.Asked.State != want {
			t.Errorf("asked for %s: %+v, want it %s", id, page.Asked, want)
		}
	}
	page = problemPage{}
	if fx.admin(t, problemsPath+"?id=nope", &page); page.Asked != nil {
		t.Errorf("asked for an unknown one: %+v", page.Asked)
	}
}

func TestProblems_row(t *testing.T) {
	fx, stats, latest := problemFixture(t)
	fx.addPattern(t, store.Pattern{ID: "p1", App: "flow", Level: "error", Template: "x <*>", FirstSeen: logStart})
	fx.addPattern(t, store.Pattern{ID: "p2", App: "flow", Level: "error", Template: "gone", FirstSeen: logStart.Add(-time.Hour)})
	stats.seen("p1", 9)
	start := fx.now.Add(-problemRange)
	stats.buckets = []logdb.PatternBucket{{ID: "p1", Time: start, Count: 4}, {ID: "other", Time: start, Count: 8},
		{ID: "p1", Time: fx.now.Add(-time.Minute), Count: 5}}
	long := strings.Repeat("é", maxProblemLine+1)
	latest.lines = []logdb.PatternLine{{ID: "other", Msg: "?"}, {ID: "p1", Time: logStart, Msg: long, Hosts: []string{"ark", "zen"}}}
	var page problemPage
	fx.admin(t, problemsPath, &page)
	if len(page.New) != 2 {
		t.Fatalf("new = %v", rowIDs(page.New))
	}
	line, seen := long[:2*(maxProblemLine-1)]+"…", "2026-12-24T09:00:00Z"
	want := problemRow{ID: "p1", State: store.StateNew, App: "flow", Hosts: []string{"ark", "zen"}, Level: "error", Template: "x <*>",
		Line: &line, LastSeen: &seen, Since: seen, Count: 9}
	want.Hits[0], want.Hits[problemSlots-1] = 4, 5
	if !reflect.DeepEqual(*page.New[0], want) {
		t.Errorf("row = %+v, want %+v", *page.New[0], want)
	}
	if p := page.New[1]; p.Line != nil || p.LastSeen != nil || p.Hosts == nil || p.Count != 0 {
		t.Errorf("one without lines = %+v", *p)
	}
	if f := (logdb.Filter{Start: fx.now.Add(-problemLineRange), End: fx.now}); !reflect.DeepEqual(latest.filter, f) ||
		!reflect.DeepEqual(latest.asked, [][]string{{"p1", "p2"}}) {
		t.Errorf("newest lines of %v in %+v", latest.asked, latest.filter)
	}
}

// One query of the log store takes only so many ids.
func TestProblems_many(t *testing.T) {
	fx, stats, latest := problemFixture(t)
	for i := range maxPatternRows + 1 {
		fx.addPattern(t, store.Pattern{ID: fmt.Sprintf("n%d", i), Level: "warn"})
	}
	for i := range maxNoLevel {
		id := fmt.Sprintf("x%d", i)
		fx.addPattern(t, store.Pattern{ID: id})
		stats.seen(id, 1)
	}
	var page problemPage
	fx.admin(t, problemsPath, &page)
	if len(page.New) != maxPatternRows || len(page.NoLevel) != maxNoLevel || !page.Truncated {
		t.Errorf("%d new, %d without a level, truncated %v", len(page.New), len(page.NoLevel), page.Truncated)
	}
	if len(latest.asked) != 2 || len(latest.asked[0]) != maxPatternRows || len(latest.asked[1]) != maxNoLevel {
		t.Errorf("%d queries for the newest lines", len(latest.asked))
	}
}

func TestProblems_state(t *testing.T) {
	fx, _, _ := problemFixture(t)
	fx.addPattern(t, store.Pattern{ID: "p1", Level: "error"})
	state := func() store.PatternState {
		t.Helper()
		ps, err := fx.store.Patterns(t.Context(), []string{"p1"})
		if err != nil || len(ps) != 1 {
			t.Fatalf("p1 = %+v, %v", ps, err)
		}
		return ps[0].State()
	}
	for _, s := range []string{"known", "done", "ignored", "new"} {
		if fx.mustSet(t, "p1", s); string(state()) != s {
			t.Errorf("state = %s, want %s", state(), s)
		}
	}
	for what, tc := range map[string]struct {
		id, state, token string
		code             int
	}{
		"unknown state":   {"p1", "fixed", adminToken, http.StatusBadRequest},
		"unknown problem": {"nope", "done", adminToken, http.StatusNotFound},
		"signed out":      {"p1", "done", "", http.StatusUnauthorized},
	} {
		if rec := fx.setState(tc.id, tc.state, tc.token); rec.Code != tc.code {
			t.Errorf("%s = %d %s, want %d", what, rec.Code, rec.Body, tc.code)
		}
	}
	for i := range store.MaxMutedPatterns {
		id := fmt.Sprintf("m%d", i)
		fx.addPattern(t, store.Pattern{ID: id})
		fx.mute(t, id)
	}
	if rec := fx.setState("p1", "ignored", adminToken); rec.Code != http.StatusConflict ||
		rec.Body.String() != `{"error":"at most 300 problems can be ignored"}`+"\n" {
		t.Errorf("the 301st = %d %s, want 409", rec.Code, rec.Body)
	}
}

// A decision about a problem that had come back is taken back with its two times.
func TestProblems_undoReturned(t *testing.T) {
	fx, _, _ := problemFixture(t)
	fx.addPattern(t, store.Pattern{ID: "p1", FirstSeen: logStart.Add(-time.Hour)}) // only its return makes it a problem
	put := func(id, body string) int {
		return fx.do(http.MethodPut, problemsPath+"/"+id+"/state", body, "Authorization", "Bearer "+adminToken,
			"Content-Type", "application/json").Code
	}
	done, back := `"doneAt":"2026-12-24T08:10:00Z"`, `"returnedAt":"2026-12-24T08:40:00Z"`
	for _, body := range []string{
		`{"state":"new",` + done + `}`,
		`{"state":"new",` + back + `}`,
		`{"state":"known",` + done + `,` + back + `}`,
		`{"state":"new","doneAt":"2026-12-24T08:41:00Z",` + back + `}`,
		`{"state":"new",` + done + `,"returnedAt":"2027-12-24T08:40:00Z"}`,
	} {
		if code := put("p1", body); code != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400", body, code)
		}
	}
	whole := `{"state":"new",` + done + `,` + back + `}`
	if code := put("nope", whole); code != http.StatusNotFound {
		t.Errorf("unknown = %d, want 404", code)
	}
	fx.mustSet(t, "p1", "known")
	if code := put("p1", whole); code != http.StatusNoContent {
		t.Fatalf("undo = %d, want 204", code)
	}
	var page problemPage
	fx.admin(t, problemsPath, &page)
	if len(page.New) != 1 || page.New[0].Since != "2026-12-24T08:40:00Z" || *page.New[0].DoneAt != "2026-12-24T08:10:00Z" {
		t.Errorf("new = %+v, want it back as before", page.New)
	}
}

// All of it is closed to API tokens.
func TestProblems_apiToken(t *testing.T) {
	fx, _, _ := problemFixture(t)
	fx.addPattern(t, store.Pattern{ID: "p1"})
	secret := fx.mint(t, "mac", 0).Secret
	for _, path := range []string{problemsPath, problemsPath + "/count"} {
		if code := fx.code(http.MethodGet, path, secret); code != http.StatusForbidden {
			t.Errorf("GET %s = %d, want 403", path, code)
		}
	}
	if rec := fx.setState("p1", "done", secret); rec.Code != http.StatusForbidden {
		t.Errorf("PUT = %d, want 403", rec.Code)
	}
}

func TestProblems_fails(t *testing.T) {
	fx, stats, latest := problemFixture(t)
	fx.addPattern(t, store.Pattern{ID: "p1", Level: "warn"})
	stats.countsErr = errors.New("down")
	if rec := fx.adminGet(problemsPath); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("counts fail = %d, want 503", rec.Code)
	}
	stats.countsErr = nil
	// Without the lines there is still something to decide on.
	for what, fail := range map[string]*error{"hits": &stats.hitsErr, "lines": &latest.err, "nothing": new(error)} {
		*fail = errors.New("down")
		var page problemPage
		if fx.admin(t, problemsPath, &page); len(page.New) != 1 || page.Incomplete != (what != "nothing") {
			t.Errorf("%s fail = %+v", what, page)
		}
		*fail = nil
	}
	none := newFixture(t, func(d *Deps) { d.Patterns = nil })
	if rec := none.adminGet(problemsPath); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("without a log store = %d, want 503", rec.Code)
	}
	if rec := none.setState("p1", "done", adminToken); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("state without a log store = %d, want 503", rec.Code)
	}
	if err := fx.store.Close(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{problemsPath, problemsPath + "/count"} {
		if rec := fx.adminGet(path); rec.Code != http.StatusInternalServerError {
			t.Errorf("%s without the database = %d, want 500", path, rec.Code)
		}
	}
	if rec := fx.setState("p1", "done", adminToken); rec.Code != http.StatusInternalServerError {
		t.Errorf("state without the database = %d, want 500", rec.Code)
	}
}
