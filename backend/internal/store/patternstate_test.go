package store

import (
	"errors"
	"slices"
	"testing"
	"time"
)

func TestSetPatternState(t *testing.T) {
	s, later := open(t), now.Add(time.Hour)
	addPatterns(t, s, Pattern{ID: "a", Level: "error", FirstSeen: now}, Pattern{ID: "i", Level: "info", FirstSeen: now},
		Pattern{ID: "s", Level: "error", FirstSeen: now, Silent: true})
	get := func(id string) Pattern {
		t.Helper()
		ps, err := s.Patterns(t.Context(), []string{id})
		if err != nil || len(ps) != 1 {
			t.Fatalf("%s = %+v, %v", id, ps, err)
		}
		return ps[0]
	}
	set := func(id string, state PatternState, at time.Time) Pattern {
		t.Helper()
		if err := s.SetPatternState(t.Context(), id, state, at); err != nil {
			t.Fatal(err)
		}
		p := get(id)
		if p.State() != state {
			t.Errorf("%s = %+v, want it %s", id, p, state)
		}
		return p
	}
	all := []PatternState{StateNew, StateKnown, StateDone, StateIgnored}
	for _, from := range all {
		for _, to := range all {
			set("a", from, now)
			set("a", to, later)
		}
	}
	// A state set again keeps its time.
	set("a", StateNew, now)
	set("a", StateDone, now)
	if p := set("a", StateDone, later); !p.DoneAt.Equal(now) {
		t.Errorf("done twice = %v", p.DoneAt)
	}
	if err := s.SetPatternsReturned(t.Context(), []string{"a", "i", "unknown"}, later); err != nil {
		t.Fatal(err)
	}
	if p := get("a"); p.State() != StateNew || p.ReturnedAt == nil || !p.ReturnedAt.Equal(later) {
		t.Errorf("returned = %+v", p)
	}
	if p := get("i"); p.ReturnedAt != nil {
		t.Errorf("one never done returned: %+v", p)
	}
	if p := set("a", StateDone, later); !p.DoneAt.Equal(later) {
		t.Errorf("done after it returned = %v, want the second time", p.DoneAt)
	}
	if err := s.SetPatternState(t.Context(), "a", "fixed", now); err == nil {
		t.Error("an unknown state was accepted")
	}
	for _, state := range all {
		if err := s.SetPatternState(t.Context(), "unknown", state, now); !errors.Is(err, ErrNoPattern) {
			t.Errorf("%s of an unknown one = %v", state, err)
		}
	}
}

// State, Problem and the queries agree on what a new problem is.
func TestNewProblems(t *testing.T) {
	s := open(t)
	for i, level := range []string{"error", "warn", "info", ""} {
		for _, state := range []string{"new", "known", "done", "ignored", "returned"} {
			p := Pattern{ID: level + "-" + state, Level: level, FirstSeen: now.Add(time.Duration(i) * time.Minute)}
			addPatterns(t, s, p)
			to := PatternState(state)
			if state == "returned" {
				to = StateDone
			}
			if err := s.SetPatternState(t.Context(), p.ID, to, now); err != nil {
				t.Fatal(err)
			}
			if state == "returned" {
				if err := s.SetPatternsReturned(t.Context(), []string{p.ID}, now.Add(time.Hour)); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	want := []string{"error-returned", "error-new", "-returned", "info-returned", "warn-returned", "warn-new"}
	ps, err := s.NewProblems(t.Context())
	var got []string
	for _, p := range ps {
		got = append(got, p.ID)
	}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("NewProblems = %q, %v, want %q", got, err, want)
	}
	if n, err := s.CountNewProblems(t.Context()); err != nil || n != len(want) {
		t.Errorf("CountNewProblems = %d, %v, want %d", n, err, len(want))
	}
	all, err := s.AllPatterns(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range all {
		if got := p.State() == StateNew && p.Problem(); got != slices.Contains(want, p.ID) {
			t.Errorf("%s is a new problem: %v", p.ID, got)
		}
	}
}
