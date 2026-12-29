package store

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"
)

// row is the stored pattern id.
func row(t *testing.T, s *Store, id string) Pattern {
	t.Helper()
	ps, err := s.Patterns(t.Context(), []string{id})
	if err != nil || len(ps) != 1 {
		t.Fatalf("%s = %+v, %v", id, ps, err)
	}
	return ps[0]
}

func group(t *testing.T, s *Store, g Grouping) Pattern {
	t.Helper()
	p, err := s.GroupPatterns(t.Context(), g, now, false)
	if err != nil {
		t.Fatalf("GroupPatterns(%+v): %v", g, err)
	}
	return p
}

func wantIDs(t *testing.T, what string, list func() ([]Pattern, error), want ...string) {
	t.Helper()
	if ps, err := list(); err != nil || !slices.Equal(patternIDs(ps), want) {
		t.Errorf("%s = %q, %v, want %q", what, patternIDs(ps), err, want)
	}
}

func TestGroupPatterns(t *testing.T) {
	s, ctx, early := open(t), t.Context(), now.Add(-time.Hour)
	addPatterns(t, s, Pattern{ID: "a", App: "flow", Level: "error", Template: "x a", Raw: true, FirstSeen: now, LastLineAt: now},
		Pattern{ID: "b", App: "flow", Level: "error", Template: "x b", Raw: true, FirstSeen: early, LastLineAt: early},
		Pattern{ID: "c", App: "flow", Level: "error", Template: "x c", Raw: true, FirstSeen: now, LastLineAt: now})
	if err := s.SetPatternsNotified(ctx, []string{"a", "b"}, now); err != nil {
		t.Fatal(err)
	}
	setMuted(t, s, "b", true, now)
	g := Grouping{ID: "g", Template: "x <*>", From: "a", FirstSeen: early, LastLineAt: now, Members: []string{"a", "b"}}

	before, err := s.AllPatterns(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := Pattern{ID: "g", App: "flow", Level: "error", Template: "x <*>", Raw: true, FirstSeen: early, LastLineAt: now, Silent: true,
		NotifiedAt: &now, GroupedAt: &now, GroupMade: true}
	if got, err := s.GroupPatterns(ctx, g, now, true); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("dry run = %+v, %v, want %+v", got, err, want)
	}
	wantAllPatterns(t, s, before...)

	if got := group(t, s, g); !reflect.DeepEqual(got, want) || !reflect.DeepEqual(row(t, s, "g"), want) {
		t.Errorf("group = %+v, want %+v", got, want)
	}
	if a, b := row(t, s, "a"), row(t, s, "b"); a.MergedInto != "g" || a.NotifiedAt == nil || b.MergedInto != "g" ||
		b.State() != StateIgnored {
		t.Errorf("members = %+v, %+v, want them in g as they were", a, b)
	}
	if ms, err := s.GroupMembers(ctx); err != nil || !slices.Equal(ms, []Member{{"a", "g"}, {"b", "g"}}) {
		t.Errorf("GroupMembers = %v, %v, want the latest first", ms, err)
	}

	// Only the group counts.
	wantIDs(t, "new", func() ([]Pattern, error) { return s.NewProblems(ctx) }, "c", "g")
	wantIDs(t, "with lines", func() ([]Pattern, error) { return s.PatternsWithLinesSince(ctx, early) }, "c", "g")
	wantIDs(t, "muted", func() ([]Pattern, error) { return s.MutedPatterns(ctx) })
	wantIDs(t, "pending", func() ([]Pattern, error) { return s.PendingPatterns(ctx) }, "c")
	wantIDs(t, "notified", func() ([]Pattern, error) { return s.NotifiedPatterns(ctx) }, "g")
	if n, err := s.CountNewProblems(ctx); err != nil || n != 2 {
		t.Errorf("CountNewProblems = %d, %v, want 2", n, err)
	}
	if totals, err := s.PatternTotals(ctx, now); err != nil || totals.Muted != 0 {
		t.Errorf("PatternTotals = %+v, %v, want none muted", totals, err)
	}
	for _, state := range []PatternState{StateNew, StateKnown, StateDone, StateIgnored} {
		if err := s.SetPatternState(ctx, "a", state, now); !errors.Is(err, ErrNoPattern) {
			t.Errorf("a member set to %s = %v, want ErrNoPattern", state, err)
		}
	}
	if err := s.RestoreReturned(ctx, "a", now, now); !errors.Is(err, ErrNoPattern) {
		t.Errorf("RestoreReturned of a member = %v, want ErrNoPattern", err)
	}
	for _, from := range []string{"a", "unknown"} {
		g := Grouping{ID: "h", Template: "h", From: from, FirstSeen: now}
		if _, err := s.GroupPatterns(ctx, g, now, false); !errors.Is(err, ErrNoPattern) {
			t.Errorf("a group from %s = %v, want ErrNoPattern", from, err)
		}
	}

	// A wider group takes the first one in, without a chain.
	setMuted(t, s, "g", true, now)
	if wide := group(t, s, Grouping{ID: "w", Template: "<*> <*>", From: "g", FirstSeen: early,
		Members: []string{"a", "b", "c", "g"}}); wide.State() != StateIgnored {
		t.Errorf("wider group = %+v, want it ignored as the first one", wide)
	}
	for _, id := range []string{"a", "b", "c", "g"} {
		if p := row(t, s, id); p.MergedInto != "w" || p.GroupedAt != nil {
			t.Errorf("%s = %+v, want it a member of w", id, p)
		}
	}

	// Its end takes away what only the groupings had made, ignored or not.
	if deleted, err := s.UngroupPattern(ctx, "w"); err != nil || !slices.Equal(deleted, []string{"g", "w"}) {
		t.Fatalf("UngroupPattern = %q, %v, want both groups' rows deleted", deleted, err)
	}
	wantAllPatterns(t, s, before...)
	wantIDs(t, "muted after", func() ([]Pattern, error) { return s.MutedPatterns(ctx) }, "b")
	wantIDs(t, "new after", func() ([]Pattern, error) { return s.NewProblems(ctx) }, "a", "c")
	for _, id := range []string{"w", "a", "unknown"} {
		if _, err := s.UngroupPattern(ctx, id); !errors.Is(err, ErrNoGroup) {
			t.Errorf("UngroupPattern(%s) = %v, want ErrNoGroup", id, err)
		}
	}
}

// Who groups an unannounced problem with an announced one still wants the daily reminder.
func TestGroupPatterns_notified(t *testing.T) {
	s, ctx, early := open(t), t.Context(), now.Add(-time.Hour)
	for _, id := range []string{"from", "a", "b", "g"} {
		addPatterns(t, s, Pattern{ID: id, Level: "error", FirstSeen: now, Silent: true})
	}
	for id, at := range map[string]time.Time{"a": now, "b": early} {
		if err := s.SetPatternsNotified(ctx, []string{id}, at); err != nil {
			t.Fatal(err)
		}
	}
	made := group(t, s, Grouping{ID: "made", From: "from", FirstSeen: now, Members: []string{"from", "a", "b"}})
	if made.NotifiedAt == nil || !made.NotifiedAt.Equal(early) || !made.Silent {
		t.Errorf("group = %+v, want it silent and announced with its first member", made)
	}
	wantIDs(t, "notified", func() ([]Pattern, error) { return s.NotifiedPatterns(ctx) }, "made")
	wantIDs(t, "pending", func() ([]Pattern, error) { return s.PendingPatterns(ctx) })

	// A row from before keeps its own.
	if g := group(t, s, Grouping{ID: "g", From: "made", FirstSeen: now, Members: []string{"from", "a", "b", "made"}}); g.NotifiedAt != nil {
		t.Errorf("existing row = %+v, want it as it was", g)
	}
}

// A pattern that has the rule for its template already becomes the group, with its own state and the latest line of all.
func TestGroupPatterns_existing(t *testing.T) {
	s, later := open(t), now.Add(time.Hour)
	addPatterns(t, s, Pattern{ID: "a", Level: "warn", FirstSeen: now, LastLineAt: later},
		Pattern{ID: "g", Level: "warn", FirstSeen: now, LastLineAt: now})
	setMuted(t, s, "g", true, now)
	before := row(t, s, "g")
	before.GroupedAt, before.LastLineAt = &now, later
	for _, last := range []time.Time{later, now} { // an earlier one does not move it back
		if got := group(t, s, Grouping{ID: "g", Template: "t", From: "a", FirstSeen: now.Add(-time.Hour), LastLineAt: last,
			Members: []string{"a"}}); !reflect.DeepEqual(got, before) {
			t.Errorf("group = %+v, want %+v", got, before)
		}
		if _, err := s.db.ExecContext(t.Context(), `UPDATE pattern SET merged_into = NULL WHERE id = 'a'`); err != nil {
			t.Fatal(err)
		}
	}
	before.GroupedAt = nil
	if deleted, err := s.UngroupPattern(t.Context(), "g"); err != nil || len(deleted) != 0 ||
		!reflect.DeepEqual(row(t, s, "g"), before) {
		t.Errorf("ungrouped = %+v, deleted %q, %v, want it still ignored", row(t, s, "g"), deleted, err)
	}
}

func TestGroupPatterns_limits(t *testing.T) {
	s, ctx := open(t), t.Context()
	of := func(app string, i int) Grouping {
		from := fmt.Sprintf("%s-%d", app, i)
		addPatterns(t, s, Pattern{ID: from, App: app, Level: "warn", FirstSeen: now})
		return Grouping{ID: "g-" + from, From: from, FirstSeen: now, Members: []string{from}}
	}
	for i := range MaxGroupsPerApp {
		group(t, s, of("flow", i))
	}
	over := of("flow", MaxGroupsPerApp)
	for _, dryRun := range []bool{true, false} {
		if _, err := s.GroupPatterns(ctx, over, now, dryRun); !errors.Is(err, ErrTooManyGroups) {
			t.Errorf("one group too many, dry run %v = %v", dryRun, err)
		}
	}
	if p := row(t, s, over.From); p.MergedInto != "" {
		t.Errorf("a refused group left %+v", p)
	}
	group(t, s, of("trakk", 0))
	over.Members = append(over.Members, "g-flow-0")
	group(t, s, over) // the absorbed one makes room

	// Members do not count for the limit of the muted ones, until they are patterns of their own again.
	muted := of("pg", 0)
	setMuted(t, s, muted.From, true, now)
	group(t, s, muted)
	for i := 1; i < MaxMutedPatterns; i++ {
		id := fmt.Sprintf("m-%d", i)
		addPatterns(t, s, Pattern{ID: id, App: "pg", FirstSeen: now})
		setMuted(t, s, id, true, now)
	}
	setMuted(t, s, muted.ID, false, now)
	addPatterns(t, s, Pattern{ID: "last", App: "pg", FirstSeen: now})
	setMuted(t, s, "last", true, now)
	if _, err := s.UngroupPattern(ctx, muted.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GroupPatterns(ctx, Grouping{ID: "x", From: "last", FirstSeen: now, Members: []string{"last"}}, now, true); !errors.Is(err, ErrTooManyMuted) {
		t.Errorf("a muted group above the limit = %v, want ErrTooManyMuted", err)
	}
}

func TestDeletePatterns_groups(t *testing.T) {
	s, ctx := open(t), t.Context()
	addPatterns(t, s, Pattern{ID: "done", Level: "error", FirstSeen: now}, Pattern{ID: "muted", Level: "error", FirstSeen: now},
		Pattern{ID: "from", Level: "error", FirstSeen: now})
	setMuted(t, s, "muted", true, now)
	if err := s.SetPatternState(ctx, "done", StateDone, now); err != nil {
		t.Fatal(err)
	}
	group(t, s, Grouping{ID: "g", From: "from", FirstSeen: now, Members: []string{"done", "muted", "from"}})
	del := func(ids []string, want ...string) {
		t.Helper()
		got, err := s.DeletePatterns(ctx, ids, now.Add(-time.Hour))
		slices.Sort(got)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("DeletePatterns(%q) = %q, %v, want %q", ids, got, err, want)
		}
	}
	del([]string{"g", "done", "muted"}, "done", "muted")
	del([]string{"g"})
	del([]string{"from"}, "from")
	del([]string{"g"}, "g")
}

func TestGroups(t *testing.T) {
	s := open(t)
	wantIDs(t, "without any", func() ([]Pattern, error) { return s.Groups(t.Context()) })
	for _, g := range []struct{ id, app, template string }{
		{"g1", "trakk", "a <*>"}, {"g2", "flow", "b <*>"}, {"g4", "flow", "a <*>"}, {"g3", "flow", "a <*>"}} {
		from := "from-" + g.id
		addPatterns(t, s, Pattern{ID: from, App: g.app, Level: "warn", FirstSeen: now},
			Pattern{ID: "single-" + g.id, App: g.app, Level: "warn", FirstSeen: now})
		group(t, s, Grouping{ID: g.id, Template: g.template, From: from, FirstSeen: now, Members: []string{from}})
	}
	setMuted(t, s, "g2", true, now)
	if err := s.SetPatternState(t.Context(), "g1", StateDone, now); err != nil {
		t.Fatal(err)
	}
	wantIDs(t, "Groups", func() ([]Pattern, error) { return s.Groups(t.Context()) }, "g3", "g4", "g2", "g1")
}

func TestPatternsOf(t *testing.T) {
	s := open(t)
	addPatterns(t, s, Pattern{ID: "a", App: "flow", Level: "warn", FirstSeen: now},
		Pattern{ID: "b", App: "flow", Level: "warn", Raw: true, FirstSeen: now},
		Pattern{ID: "c", App: "flow", Level: "error", FirstSeen: now}, Pattern{ID: "d", App: "pg", Level: "warn", FirstSeen: now})
	wantIDs(t, "PatternsOf", func() ([]Pattern, error) { return s.PatternsOf(t.Context(), "flow", "warn", true) }, "b")
}
