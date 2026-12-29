package httpapi

import (
	"context"
	"encoding/json"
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
	"github.com/trick77/smaug/internal/pattern"
	"github.com/trick77/smaug/internal/store"
)

func (fx *fixture) postGroup(id, body, token string) *httptest.ResponseRecorder {
	return fx.do(http.MethodPost, problemsPath+"/"+id+"/group", body, "Authorization", "Bearer "+token,
		"Content-Type", "application/json")
}

// mustGroup groups by the word after "login" and returns the group's id.
func (fx *fixture) mustGroup(t *testing.T, id string) string {
	t.Helper()
	rec := fx.postGroup(id, `{"words":[1]}`, adminToken)
	var g groupAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &g); rec.Code != http.StatusOK || err != nil {
		t.Fatalf("group %s = %d %s", id, rec.Code, rec.Body)
	}
	return g.ID
}

// addLogins stores a warning of flow for each id, the first one seen last.
func (fx *fixture) addLogins(t *testing.T, ids ...string) {
	t.Helper()
	for i, id := range ids {
		fx.addPattern(t, store.Pattern{ID: id, App: "flow", Level: "warn", Template: "login " + id,
			FirstSeen: logStart.Add(-time.Duration(i) * time.Hour)})
	}
}

func TestGroup_routes(t *testing.T) {
	fx, _, _ := problemFixture(t)
	fx.addLogins(t, "bob", "ann")
	fx.addPattern(t, store.Pattern{ID: "wide", App: "flow", Level: "warn", Template: "logout bob"})
	fx.addPattern(t, store.Pattern{ID: pattern.Overflow("flow"), App: "flow", Template: pattern.OverflowTemplate})
	id := pattern.ID("flow", "warn", "login <*>", false)
	want := `{"id":"` + id + `","template":"login \u003c*\u003e","members":2,"state":"new"}` + "\n"
	answer := func(rec *httptest.ResponseRecorder) string {
		return strings.NewReplacer("<", `\u003c`, ">", `\u003e`).Replace(rec.Body.String())
	}
	if rec := fx.postGroup("bob", `{"words":[1],"dryRun":true}`, adminToken); rec.Code != http.StatusOK || answer(rec) != want {
		t.Errorf("dry run = %d %s, want %s", rec.Code, rec.Body, want)
	}
	if ps, err := fx.store.AllPatterns(t.Context()); err != nil || len(ps) != 4 ||
		slices.ContainsFunc(ps, func(p store.Pattern) bool { return p.MergedInto != "" || p.GroupedAt != nil }) {
		t.Errorf("a dry run wrote: %+v, %v", ps, err)
	}
	if rec := fx.postGroup("bob", `{"words":[1]}`, adminToken); rec.Code != http.StatusOK || answer(rec) != want {
		t.Errorf("group = %d %s, want %s", rec.Code, rec.Body, want)
	}
	secret := fx.mint(t, "mac", 0).Secret
	for what, tc := range map[string]struct {
		id, body, token string
		code            int
		says            string
	}{
		"no words":         {"wide", `{}`, adminToken, http.StatusBadRequest, "no word"},
		"word beyond":      {"wide", `{"words":[2]}`, adminToken, http.StatusBadRequest, "no word 2"},
		"masked word":      {id, `{"words":[1]}`, adminToken, http.StatusBadRequest, "variable already"},
		"unknown field":    {"wide", `{"words":[1],"x":1}`, adminToken, http.StatusBadRequest, ""},
		"overflow":         {pattern.Overflow("flow"), `{"words":[1]}`, adminToken, http.StatusBadRequest, "in common"},
		"unknown problem":  {"nope", `{"words":[1]}`, adminToken, http.StatusNotFound, "no such problem"},
		"member":           {"bob", `{"words":[1]}`, adminToken, http.StatusNotFound, "no such problem"},
		"partial overlap":  {"wide", `{"words":[0]}`, adminToken, http.StatusConflict, "login <*>"},
		"API token":        {"wide", `{"words":[1]}`, secret, http.StatusForbidden, ""},
		"signed out":       {"wide", `{"words":[1]}`, "", http.StatusUnauthorized, ""},
		"every index fits": {"wide", `{"words":[` + strings.Repeat("511,", 511) + `511]}`, adminToken, http.StatusBadRequest, "no word 511"},
	} {
		rec := fx.postGroup(tc.id, tc.body, tc.token)
		var e struct{ Error string }
		if err := json.Unmarshal(rec.Body.Bytes(), &e); rec.Code != tc.code || err != nil || !strings.Contains(e.Error, tc.says) {
			t.Errorf("%s = %d %s, want %d with %q", what, rec.Code, rec.Body, tc.code, tc.says)
		}
	}
	del := func(id, token string) int { return fx.code(http.MethodDelete, problemsPath+"/"+id+"/group", token) }
	for _, tc := range []struct {
		id, token string
		code      int
	}{{id, secret, http.StatusForbidden}, {"bob", adminToken, http.StatusNotFound}, {id, adminToken, http.StatusNoContent},
		{id, adminToken, http.StatusNotFound}} {
		if code := del(tc.id, tc.token); code != tc.code {
			t.Errorf("DELETE of %s = %d, want %d", tc.id, code, tc.code)
		}
	}
	none := newFixture(t, func(d *Deps) { d.Patterns = nil })
	if rec := none.postGroup("bob", `{"words":[1]}`, adminToken); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("POST without a log store = %d, want 503", rec.Code)
	}
	if code := none.code(http.MethodDelete, problemsPath+"/bob/group", adminToken); code != http.StatusServiceUnavailable {
		t.Errorf("DELETE without a log store = %d, want 503", code)
	}
}

func TestGroup_limits(t *testing.T) {
	fx, _, _ := problemFixture(t)
	for i := range store.MaxGroupsPerApp + 1 {
		id := fmt.Sprintf("p%d", i)
		fx.addPattern(t, store.Pattern{ID: id, App: "flow", Level: "warn", Template: id + " x"})
		if i < store.MaxGroupsPerApp {
			fx.mustGroup(t, id)
			continue
		}
		if rec := fx.postGroup(id, `{"words":[1]}`, adminToken); rec.Code != http.StatusConflict ||
			!strings.Contains(rec.Body.String(), "at most 50 groups") {
			t.Errorf("one group too many = %d %s", rec.Code, rec.Body)
		}
	}
}

// Two problems are one row with the lines of both.
func TestGroup_problems(t *testing.T) {
	fx, stats, latest := problemFixture(t)
	fx.addLogins(t, "bob", "ann")
	stats.seen("bob", 3)
	stats.seen("ann", 4)
	start := fx.now.Add(-problemRange)
	stats.buckets = []logdb.PatternBucket{{ID: "bob", Time: start, Count: 3}, {ID: "ann", Time: start, Count: 1},
		{ID: "ann", Time: fx.now.Add(-time.Minute), Count: 3}}
	latest.lines = []logdb.PatternLine{{ID: "ann", Time: logStart.Add(time.Minute), Msg: "login ann!", Hosts: []string{"ark", "zen"}},
		{ID: "bob", Time: logStart, Msg: "login bob!", Hosts: []string{"ark", "bee"}}}
	id := fx.mustGroup(t, "bob")
	latest.asked = nil
	var page problemPage
	fx.admin(t, problemsPath+"?id=ann", &page)
	line, seen := "login ann!", "2026-12-24T09:01:00Z"
	want := problemRow{ID: id, State: store.StateNew, App: "flow", Hosts: []string{"ark", "bee", "zen"}, Level: "warn",
		Template: "login <*>", Line: &line, LastSeen: &seen, Since: "2026-12-24T08:00:00Z", Count: 7, Group: true, Members: 2}
	want.Hits[0], want.Hits[problemSlots-1] = 4, 3
	if len(page.New) != 1 || !reflect.DeepEqual(*page.New[0], want) {
		t.Errorf("new = %+v, want one %+v", page.New, want)
	}
	if page.Asked == nil || page.Asked.ID != id || page.AskedID != "ann" {
		t.Errorf("asked for a member = %q, %+v, want its group", page.AskedID, page.Asked)
	}
	if !reflect.DeepEqual(latest.asked, [][]string{{id, "bob", "ann"}}) {
		t.Errorf("newest lines of %v", latest.asked)
	}
	if rec := fx.setState("bob", "known", adminToken); rec.Code != http.StatusNotFound {
		t.Errorf("a member's state = %d, want 404", rec.Code)
	}
	fx.mustSet(t, id, "known")
	page = problemPage{}
	if fx.admin(t, problemsPath, &page); len(page.New) != 0 || !slices.Equal(rowIDs(page.Known), []string{id}) {
		t.Errorf("known = %v, new = %v", rowIDs(page.Known), rowIDs(page.New))
	}

	// The API's patterns stay apart, muted as their group.
	fx.mustSet(t, id, "ignored")
	for _, show := range []string{showAll, showMuted} {
		got, ids := fx.patterns(t, "show="+show)
		if slices.Sort(ids); !slices.Equal(slices.DeleteFunc(ids, func(p string) bool { return p == id }), []string{"ann", "bob"}) {
			t.Errorf("patterns, %s = %v", show, ids)
		}
		for _, p := range got.Patterns {
			if !p.Muted {
				t.Errorf("patterns, %s: %+v is not muted", show, p)
			}
		}
	}
}

// Every group is listed, also where no other list has it.
func TestGroup_list(t *testing.T) {
	fx, stats, latest := problemFixture(t)
	fx.addLogins(t, "bob", "ann", "eve")
	fx.addPattern(t, store.Pattern{ID: "quiet", App: "flow", Level: "warn", Template: "logout bob"})
	fx.addPattern(t, store.Pattern{ID: "noise", App: "ark", Level: "warn", Template: "scan bob"})
	fx.addPattern(t, store.Pattern{ID: "single", App: "flow", Level: "warn", Template: "boom"})
	done, known, ignored := fx.mustGroup(t, "bob"), fx.mustGroup(t, "quiet"), fx.mustGroup(t, "noise")
	fx.mustSet(t, done, "done")
	fx.mustSet(t, known, "known")
	fx.mustSet(t, ignored, "ignored")
	stats.seen("ann", 4)
	stats.seen("noise", 3)
	start := fx.now.Add(-problemRange)
	stats.buckets = []logdb.PatternBucket{{ID: "ann", Time: start, Count: 4}, {ID: "noise", Time: start, Count: 3}}
	latest.lines = []logdb.PatternLine{{ID: "ann", Time: logStart, Msg: "login ann!", Hosts: []string{"ark"}}}

	var page problemPage
	fx.admin(t, problemsPath+"?id=bob", &page)
	if got := rowIDs(page.Groups); !slices.Equal(got, []string{ignored, done, known}) {
		t.Fatalf("groups = %v, want %v", got, []string{ignored, done, known})
	}
	if len(page.Known) != 0 || !slices.Equal(rowIDs(page.New), []string{"single"}) {
		t.Errorf("known = %v, new = %v", rowIDs(page.Known), rowIDs(page.New))
	}
	if g := page.Groups[0]; g.State != store.StateIgnored || g.Members != 1 || g.Count != 3 || g.Hits[0] != 3 ||
		len(page.Ignored) != 1 || !reflect.DeepEqual(g, page.Ignored[0]) {
		t.Errorf("ignored group = %+v, in ignored %+v", g, page.Ignored)
	}
	if g := page.Groups[1]; g.State != store.StateDone || g.Members != 3 || g.Count != 4 || g.Hits[0] != 4 || g.Line == nil ||
		*g.Line != "login ann!" || !slices.Equal(g.Hosts, []string{"ark"}) || !reflect.DeepEqual(g, page.Asked) {
		t.Errorf("done group = %+v, asked %+v", g, page.Asked)
	}
	if g := page.Groups[2]; g.State != store.StateKnown || g.Members != 1 || g.Count != 0 || g.Line != nil {
		t.Errorf("known group without lines = %+v", g)
	}

	for i, id := range []string{ignored, done, known} {
		if code := fx.code(http.MethodDelete, problemsPath+"/"+id+"/group", adminToken); code != http.StatusNoContent {
			t.Fatalf("DELETE of %s = %d", id, code)
		}
		page = problemPage{}
		fx.admin(t, problemsPath, &page)
		if got, want := rowIDs(page.Groups), []string{ignored, done, known}[i+1:]; !slices.Equal(got, want) {
			t.Errorf("groups after the end of %s = %v, want %v", id, got, want)
		}
	}
	if page.Groups == nil {
		t.Error("groups = null, want an empty list")
	}
}

// A group that no other list has costs no read of the hits, only one of its newest line.
func TestGroup_listReads(t *testing.T) {
	fx, stats, latest := problemFixture(t)
	fx.addLogins(t, "bob", "ann")
	done := fx.mustGroup(t, "bob")
	fx.mustSet(t, done, "done")
	stats.seen("ann", 4)
	latest.lines = []logdb.PatternLine{{ID: "ann", Time: logStart, Msg: "login ann!", Hosts: []string{"ark"}}}
	doneIDs := []string{done, "bob", "ann"}
	get := func() (page problemPage) {
		t.Helper()
		stats.hitIDs, latest.asked = nil, nil
		fx.admin(t, problemsPath, &page)
		return page
	}
	page := get()
	if len(stats.hitIDs) != 0 || !reflect.DeepEqual(latest.asked, [][]string{doneIDs}) {
		t.Errorf("hits of %v, newest lines of %v, want only the lines of %v", stats.hitIDs, latest.asked, doneIDs)
	}
	if len(page.Groups) != 1 || page.Incomplete {
		t.Fatalf("page = %+v, want one group and complete", page)
	}
	if g := page.Groups[0]; g.Line == nil || *g.Line != "login ann!" || g.LastSeen == nil || *g.LastSeen != logTime(logStart) ||
		!slices.Equal(g.Hosts, []string{"ark"}) {
		t.Errorf("done group = %+v, want its newest line", g)
	}

	latest.err = errors.New("down")
	if page = get(); !page.Incomplete || len(page.Groups) != 1 || page.Groups[0].LastSeen != nil {
		t.Errorf("newest lines fail = %+v, want the group and incomplete", page)
	}
	latest.err = nil

	fx.addPattern(t, store.Pattern{ID: "noise", App: "ark", Level: "warn", Template: "scan bob"})
	ignored := fx.mustGroup(t, "noise")
	fx.mustSet(t, ignored, "ignored")
	stats.buckets = []logdb.PatternBucket{{ID: "noise", Time: fx.now.Add(-problemRange), Count: 3}}
	page = get()
	ignoredIDs := []string{ignored, "noise"}
	if !reflect.DeepEqual(stats.hitIDs, [][]string{ignoredIDs}) || !reflect.DeepEqual(latest.asked, [][]string{ignoredIDs, doneIDs}) {
		t.Errorf("hits of %v, newest lines of %v, want the hits of %v only", stats.hitIDs, latest.asked, ignoredIDs)
	}
	if len(page.Ignored) != 1 || page.Ignored[0].Hits[0] != 3 {
		t.Errorf("ignored = %+v, want its hits once", page.Ignored)
	}
}

// The groups have no limit of their own, the one per app bounds them.
func TestGroup_listMany(t *testing.T) {
	fx, _, _ := problemFixture(t)
	const n = maxPatternRows + 20
	for i := range n {
		from := fmt.Sprintf("p%d", i)
		fx.addPattern(t, store.Pattern{ID: from, App: fmt.Sprintf("app%d", i/store.MaxGroupsPerApp), Level: "warn", KnownAt: &fx.now})
		if _, err := fx.store.GroupPatterns(t.Context(), store.Grouping{ID: "g-" + from, Template: from + " <*>", From: from,
			FirstSeen: fx.now, LastLineAt: fx.now, Members: []string{from}}, fx.now, false); err != nil {
			t.Fatal(err)
		}
	}
	var page problemPage
	if fx.admin(t, problemsPath, &page); len(page.Groups) != n || page.Truncated {
		t.Errorf("%d groups, truncated %v, want all %d", len(page.Groups), page.Truncated, n)
	}
}

// Without the counts too a group stands for its members, by the latest line of them all.
func TestGroup_uncounted(t *testing.T) {
	fx := newFixture(t, func(d *Deps) {
		d.PatternCounts = func(context.Context, logdb.Filter) ([]logdb.PatternCount, error) { return nil, errors.New("down") }
		d.PatternHits = func(context.Context, logdb.Filter, []string, time.Duration) ([]logdb.PatternBucket, error) {
			return nil, nil
		}
		d.PatternLatest = func(context.Context, logdb.Filter, []string) ([]logdb.PatternLine, error) { return nil, nil }
	})
	for id, age := range map[string]time.Duration{"bob": 2 * problemRange, "ann": time.Hour} {
		fx.addPattern(t, store.Pattern{ID: id, App: "flow", Level: "warn", Template: "login " + id, KnownAt: &fx.now,
			LastLineAt: fx.now.Add(-age)})
	}
	id := fx.mustGroup(t, "bob")
	var page problemPage
	fx.admin(t, problemsPath+"?id=ann", &page)
	if !page.Uncounted || !slices.Equal(rowIDs(page.Known), []string{id}) || page.Known[0].Members != 2 ||
		page.Asked == nil || page.Asked.ID != id {
		t.Errorf("page = %+v, known %v, want only the group", page, rowIDs(page.Known))
	}
}

// One read of the log store takes only so many ids, and a group's oldest members are left out.
func TestGroup_manyMembers(t *testing.T) {
	fx, _, latest := problemFixture(t)
	ids := make([]string, maxGroupPatterns+5)
	for i := range ids {
		ids[i] = fmt.Sprintf("m%d", i)
	}
	fx.addLogins(t, ids...)
	id := fx.mustGroup(t, ids[0])
	var page problemPage
	if fx.admin(t, problemsPath, &page); len(page.New) != 1 || page.New[0].Members != len(ids) {
		t.Fatalf("new = %+v", page.New)
	}
	for _, asked := range latest.asked {
		if len(asked) > maxPatternRows {
			t.Errorf("%d ids in one read", len(asked))
		}
	}
	if got := slices.Concat(latest.asked...); !slices.Equal(got, append([]string{id}, ids[:maxGroupPatterns-1]...)) {
		t.Errorf("%d ids asked for, want the group and its latest members", len(got))
	}
}

func TestGroup_logs(t *testing.T) {
	fx, logs := logFixture(t)
	fx.addLogins(t, "bob", "ann")
	fx.addPattern(t, store.Pattern{ID: "single"})
	id := fx.mustGroup(t, "bob")
	field := logdb.PatternField + "="
	logs.add(logStart, "m")
	logs.recs[0].Fields[logdb.PatternField] = "ann"
	get := func(more ...string) (logdb.Filter, logPage) {
		t.Helper()
		logs.got = nil
		var p logPage
		fx.admin(t, logsPath(more...), &p)
		return logs.got[0], p
	}
	all := []string{id, "bob", "ann"}
	f, page := get("field", field+id, "field", "a=b")
	if !slices.Equal(f.Patterns, all) || !slices.Equal(f.Fields, []logdb.FieldFilter{{Name: "a", Value: "b"}}) {
		t.Errorf("lines of the group: patterns %v, fields %v", f.Patterns, f.Fields)
	}
	if want := map[string]string{id: "login <*>", "ann": "login ann"}; !reflect.DeepEqual(page.Patterns, want) {
		t.Errorf("templates = %v, want %v", page.Patterns, want)
	}
	for _, other := range []string{"single", "bob"} {
		if f, _ := get("field", field+other); f.Patterns != nil ||
			!slices.Equal(f.Fields, []logdb.FieldFilter{{Name: logdb.PatternField, Value: other}}) {
			t.Errorf("lines of %s: patterns %v, fields %v", other, f.Patterns, f.Fields)
		}
	}

	if _, err := fx.store.UngroupPattern(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	fx.mute(t, "bob")
	if id = fx.mustGroup(t, "ann"); id != all[0] {
		t.Fatalf("grouped again as %s", id)
	}
	fx.mustSet(t, id, "new")
	if f, _ := get("muted", "hide"); f.NotPatterns != nil {
		t.Errorf("left out %v, want nothing: the group is not muted", f.NotPatterns)
	}
	fx.mustSet(t, id, "ignored")
	fx.mute(t, "single")
	want := []string{id, "single", "bob", "ann"}
	if id > "single" {
		want[0], want[1] = want[1], want[0]
	}
	if f, _ := get("muted", "hide"); !slices.Equal(f.NotPatterns, want) {
		t.Errorf("left out %v, want %v", f.NotPatterns, want)
	}
}

// Both conditions share one query.
func TestGroup_logsLimit(t *testing.T) {
	fx, logs := logFixture(t)
	ids := make([]string, maxGroupPatterns+5)
	for i := range ids {
		ids[i] = fmt.Sprintf("m%d", i)
	}
	fx.addLogins(t, ids...)
	id := fx.mustGroup(t, ids[0])
	fx.addPattern(t, store.Pattern{ID: "single"})
	fx.mute(t, "single")
	fx.admin(t, logsPath("muted", "hide", "field", logdb.PatternField+"="+id), &logPage{})
	f := logs.got[0]
	if !slices.Equal(f.NotPatterns, []string{"single"}) ||
		!slices.Equal(f.Patterns, append([]string{id}, ids[:maxGroupPatterns-2]...)) {
		t.Errorf("%d patterns, without %v", len(f.Patterns), f.NotPatterns)
	}

	// A long search leaves room for fewer, in the same order, but always for the group itself.
	search := func(exact string) logdb.Filter {
		logs.got = nil
		fx.admin(t, logsPath("muted", "hide", "field", logdb.PatternField+"="+id, "q", strings.Repeat("a", maxSearchBytes),
			"host", exact), &logPage{})
		return logs.got[0]
	}
	const exactBytes = maxExactBytes - 100 // the field filter counts too
	f = search(strings.Repeat("h", exactBytes))
	bare := f
	bare.Patterns, bare.NotPatterns = nil, nil
	n := len(f.Patterns)
	if n < 500 || n >= maxGroupPatterns-1 || n+len(f.NotPatterns) != logdb.PatternRoom(bare) ||
		!slices.Equal(f.NotPatterns, []string{"single"}) || !slices.Equal(f.Patterns, append([]string{id}, ids[:n-1]...)) {
		t.Errorf("long search: %d patterns, without %v", n, f.NotPatterns)
	}
	if f = search(strings.Repeat("\x01", exactBytes)); len(f.Patterns) == 0 || f.Patterns[0] != id ||
		len(f.Patterns)+len(f.NotPatterns) > 200 {
		t.Errorf("longest search: %d patterns, without %v", len(f.Patterns), f.NotPatterns)
	}
}

func TestGroup_cut(t *testing.T) {
	fx, _, _ := problemFixture(t)
	msg := "login bob" + strings.Repeat(" failed again", 60)
	fx.addPattern(t, store.Pattern{ID: "long", App: "flow", Level: "warn", Template: pattern.Mask(msg)})
	fx.addLogins(t, "ann")
	cut := func() map[string]bool {
		var page problemPage
		fx.admin(t, problemsPath, &page)
		out := map[string]bool{}
		for _, row := range page.New {
			out[row.ID] = row.Cut
		}
		return out
	}
	if got := cut(); !reflect.DeepEqual(got, map[string]bool{"long": true, "ann": false}) {
		t.Errorf("cut = %v", got)
	}
	id := fx.mustGroup(t, "long") // the rule is shorter, its end is as open
	if got := cut(); !got[id] {
		t.Errorf("cut = %v, want the group's rule too", got)
	}
}

func TestGroup_stats(t *testing.T) {
	fx, s := statsFixture(t)
	fx.addLogins(t, "bob", "ann")
	s.msgs = []logdb.PatternCount{lines("bob", 3, 1), lines("ann", 4, 2)}
	s.prevMsgs = []logdb.PatternCount{lines("ann", 1, 0)}
	s.hits = []logdb.PatternBucket{{ID: "bob", Time: logStart, Count: 3}, {ID: "ann", Time: logStart, Count: 4}}
	s.oldestPattern = covered
	id := fx.mustGroup(t, "bob")
	got, ids := fx.messages(t, "")
	if !slices.Equal(ids, []string{id}) {
		t.Fatalf("messages = %v, want the group", ids)
	}
	if m := got.Messages[0]; m.Count != 7 || m.New || m.LastSeen != logTime(logStart.Add(2)) || m.Buckets[0] != 7 {
		t.Errorf("message = %+v, want the lines of both", m)
	}
	s.filters = nil
	fx.admin(t, statsPaths[0]+"?field="+logdb.PatternField+"%3D"+id, &logHistogram{})
	if want := []string{id, "bob", "ann"}; !slices.Equal(s.filters[0].Patterns, want) {
		t.Errorf("histogram of %v, want %v", s.filters[0].Patterns, want)
	}
}
