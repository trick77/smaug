package store

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"
)

// testPatterns are n silent patterns in id order.
func testPatterns(n int) []Pattern {
	ps := make([]Pattern, n)
	for i := range ps {
		ps[i] = Pattern{ID: fmt.Sprintf("%016x", i), App: "flow", Level: "warn", Template: fmt.Sprintf("t%d <n>", i),
			FirstSeen: now, Silent: true}
	}
	return ps
}

func patternIDs(ps []Pattern) []string {
	ids := make([]string, len(ps))
	for i, p := range ps {
		ids[i] = p.ID
	}
	return ids
}

func addPatterns(t *testing.T, s *Store, ps ...Pattern) {
	t.Helper()
	if err := s.AddPatterns(t.Context(), ps); err != nil {
		t.Fatalf("AddPatterns: %v", err)
	}
}

func setMuted(t *testing.T, s *Store, id string, muted bool, at time.Time) {
	t.Helper()
	if err := s.SetPatternMuted(t.Context(), id, muted, at); err != nil {
		t.Fatalf("SetPatternMuted(%s, %v): %v", id, muted, err)
	}
}

func wantAllPatterns(t *testing.T, s *Store, want ...Pattern) {
	t.Helper()
	got, err := s.AllPatterns(t.Context())
	if err != nil {
		t.Fatalf("AllPatterns: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("AllPatterns = %+v, want %+v", got, want)
	}
}

func wantMuted(t *testing.T, s *Store, want ...Pattern) {
	t.Helper()
	got, err := s.MutedPatterns(t.Context())
	if err != nil {
		t.Fatalf("MutedPatterns: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("MutedPatterns = %+v, want %+v", got, want)
	}
}

func TestAddPatterns(t *testing.T) {
	s, later := open(t), now.Add(time.Hour)
	addPatterns(t, s)
	wantAllPatterns(t, s)
	a := Pattern{ID: "a", App: "flow", Level: "error", Template: "failed <n>", FirstSeen: now}
	b := Pattern{ID: "b", App: "netra", Template: "raw <ip>", Raw: true, FirstSeen: now}
	asMuted := b
	asMuted.MutedAt, asMuted.NotifiedAt = &later, &later // do not count
	addPatterns(t, s, asMuted, a)
	wantAllPatterns(t, s, a, b)

	// A known id keeps its first time, its mute and whether it is silent, also twice in one call; the new one beside it is
	// stored.
	setMuted(t, s, "a", true, now)
	a.MutedAt, a.Silent = &now, true
	c := Pattern{ID: "c", App: "flow", Template: "new", FirstSeen: later, Silent: true}
	againA, againB := a, b
	againA.FirstSeen, againA.MutedAt, againB.FirstSeen, againB.Silent = later, nil, later, true
	addPatterns(t, s, againA, againB, c, c)
	wantAllPatterns(t, s, a, b, c)
}

func TestAddPatterns_allOrNone(t *testing.T) {
	s := open(t)
	if _, err := s.db.ExecContext(t.Context(), `CREATE TRIGGER refuse BEFORE INSERT ON pattern WHEN NEW.id = 'bad'
		BEGIN SELECT RAISE(ABORT, 'refused'); END`); err != nil {
		t.Fatal(err)
	}
	if err := s.AddPatterns(t.Context(), []Pattern{{ID: "a", FirstSeen: now}, {ID: "bad", FirstSeen: now}}); err == nil {
		t.Error("AddPatterns with a refused row succeeded")
	}
	wantAllPatterns(t, s)
}

func TestPatterns(t *testing.T) {
	s := open(t)
	ps := testPatterns(2*idChunk + 10)
	addPatterns(t, s, ps...)
	stored, notAsked := ps[1:], ps[0]
	ids := patternIDs(stored)
	slices.Reverse(ids)
	// Unknown ids and one asked for twice, far enough apart for two chunks.
	ids = append(ids, "unknown", ids[0], notAsked.ID+"x")
	got, err := s.Patterns(t.Context(), ids)
	if err != nil {
		t.Fatalf("Patterns: %v", err)
	}
	if !reflect.DeepEqual(got, stored) {
		t.Errorf("Patterns = %d rows, want the %d asked for, by id", len(got), len(stored))
	}
	for _, ids := range [][]string{nil, {"unknown"}} {
		if got, err := s.Patterns(t.Context(), ids); err != nil || len(got) != 0 {
			t.Errorf("Patterns(%q) = %+v, %v, want none", ids, got, err)
		}
	}
}

func TestSetPatternMuted(t *testing.T) {
	s, later := open(t), now.Add(time.Hour)
	ps := testPatterns(3)
	addPatterns(t, s, ps...)
	wantMuted(t, s)
	setMuted(t, s, ps[2].ID, true, now)
	setMuted(t, s, ps[0].ID, true, later)
	setMuted(t, s, ps[2].ID, true, later) // keeps the first time
	first, last := ps[0], ps[2]
	first.MutedAt, last.MutedAt = &later, &now
	wantMuted(t, s, first, last)
	wantAllPatterns(t, s, first, ps[1], last)

	setMuted(t, s, ps[2].ID, false, later)
	setMuted(t, s, ps[2].ID, false, later)
	wantMuted(t, s, first)
	setMuted(t, s, ps[2].ID, true, later)
	last.MutedAt = &later
	wantMuted(t, s, first, last)

	for _, muted := range []bool{true, false} {
		if err := s.SetPatternMuted(t.Context(), "unknown", muted, now); !errors.Is(err, ErrNoPattern) {
			t.Errorf("SetPatternMuted(unknown, %v) = %v, want ErrNoPattern", muted, err)
		}
	}
}

func TestSetPatternMuted_limit(t *testing.T) {
	s, later := open(t), now.Add(time.Hour)
	ps := testPatterns(MaxMutedPatterns + 1)
	addPatterns(t, s, ps...)
	for i := range MaxMutedPatterns {
		setMuted(t, s, ps[i].ID, true, now)
		ps[i].MutedAt = &now
	}
	over := ps[MaxMutedPatterns].ID
	if err := s.SetPatternMuted(t.Context(), over, true, later); !errors.Is(err, ErrTooManyMuted) {
		t.Errorf("one mute too many = %v, want ErrTooManyMuted", err)
	}
	if err := s.SetPatternMuted(t.Context(), "unknown", true, later); !errors.Is(err, ErrNoPattern) {
		t.Errorf("muting an unknown id at the limit = %v, want ErrNoPattern", err)
	}
	setMuted(t, s, ps[0].ID, true, later) // already muted: no slot needed
	wantAllPatterns(t, s, ps...)

	setMuted(t, s, ps[0].ID, false, later)
	setMuted(t, s, over, true, later)
	ps[0].MutedAt, ps[MaxMutedPatterns].MutedAt = nil, &later
	wantAllPatterns(t, s, ps...)
}

func TestSetPatternMuted_concurrentAtLimit(t *testing.T) {
	const rivals = 4
	s := open(t)
	ps := testPatterns(MaxMutedPatterns - 1 + rivals)
	addPatterns(t, s, ps...)
	for _, p := range ps[rivals:] {
		setMuted(t, s, p.ID, true, now)
	}
	errs := make(chan error, rivals)
	for _, p := range ps[:rivals] {
		go func() { errs <- s.SetPatternMuted(t.Context(), p.ID, true, now) }()
	}
	won := 0
	for range rivals {
		switch err := <-errs; {
		case err == nil:
			won++
		case !errors.Is(err, ErrTooManyMuted):
			t.Errorf("SetPatternMuted = %v, want ErrTooManyMuted", err)
		}
	}
	muted, err := s.MutedPatterns(t.Context())
	if err != nil || won != 1 || len(muted) != MaxMutedPatterns {
		t.Errorf("%d rivals got the last slot, %d muted, %v, want 1 and %d", won, len(muted), err, MaxMutedPatterns)
	}
}

func TestDeleteUnmutedPatterns(t *testing.T) {
	s := open(t)
	ps := testPatterns(2*idChunk + 10)
	addPatterns(t, s, ps...)
	muted, notAsked := ps[0], ps[1]
	setMuted(t, s, muted.ID, true, now)
	muted.MutedAt = &now
	want := patternIDs(ps[2:])
	got, err := s.DeleteUnmutedPatterns(t.Context(), append([]string{"unknown", muted.ID, want[0]}, want...))
	if err != nil {
		t.Fatalf("DeleteUnmutedPatterns: %v", err)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("DeleteUnmutedPatterns = %d ids, want the %d unmuted known ones", len(got), len(want))
	}
	wantAllPatterns(t, s, muted, notAsked)
	for _, ids := range [][]string{nil, {"unknown", muted.ID, want[0]}} {
		if got, err := s.DeleteUnmutedPatterns(t.Context(), ids); err != nil || len(got) != 0 {
			t.Errorf("DeleteUnmutedPatterns(%q) = %q, %v, want none", ids, got, err)
		}
	}
	wantAllPatterns(t, s, muted, notAsked)
}
