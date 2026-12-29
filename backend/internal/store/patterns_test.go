package store

import (
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"testing/fstest"
	"time"

	"github.com/trick77/ship/kit/migrate"
	"github.com/trick77/ship/kit/sqlitex"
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

func muteState(muted bool) PatternState {
	if muted {
		return StateIgnored
	}
	return StateNew
}

func setMuted(t *testing.T, s *Store, id string, muted bool, at time.Time) {
	t.Helper()
	if err := s.SetPatternState(t.Context(), id, muteState(muted), at); err != nil {
		t.Fatalf("SetPatternState(%s, muted %v): %v", id, muted, err)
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

func TestSetPatternsLastLine(t *testing.T) {
	s := open(t)
	ps := testPatterns(3)
	for i := range ps {
		ps[i].LastLineAt = now
	}
	addPatterns(t, s, ps...)
	later := now.Add(time.Hour)
	if err := s.SetPatternsLastLine(t.Context(), map[string]time.Time{ps[0].ID: later, ps[1].ID: now.Add(-time.Hour),
		"unknown": later}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPatternsLastLine(t.Context(), nil); err != nil {
		t.Errorf("of none: %v", err)
	}
	ps[0].LastLineAt = later
	wantAllPatterns(t, s, ps...)
	for since, want := range map[time.Time][]Pattern{now: ps, now.Add(time.Second): ps[:1], later: ps[:1], later.Add(time.Second): nil} {
		if got, err := s.PatternsWithLinesSince(t.Context(), since); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("PatternsWithLinesSince(%v) = %+v, %v, want %+v", since, got, err, want)
		}
	}
}

// Of a pattern from before the column nobody knows its last line: it counts as just logged, not as long silent.
func TestMigrateLastLine_existingRows(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "app.db")
	db, err := sql.Open("sqlite3", sqlitex.DSN(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	all, err := fs.Glob(migrationsFS, "migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	before := fstest.MapFS{}
	for _, name := range all {
		if path.Base(name) >= "0008" {
			continue
		}
		script, err := migrationsFS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		before[path.Base(name)] = &fstest.MapFile{Data: script}
	}
	if _, err := migrate.Up(t.Context(), db, before, migrate.Options{Dialect: migrate.SQLite}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO pattern (id, app, level, template, raw, first_seen)
		VALUES ('a', 'flow', 'error', 't', 0, 1)`); err != nil {
		t.Fatal(err)
	}
	begun := time.Now().Truncate(time.Second)
	s, err := Open(t.Context(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if ps, err := s.PatternsWithLinesSince(t.Context(), begun); err != nil || len(ps) != 1 {
		t.Errorf("logged since the migration = %+v, %v, want the one there was", ps, err)
	}
}

func TestPatternTotals(t *testing.T) {
	s := open(t)
	if got, err := s.PatternTotals(t.Context(), now); err != nil || got != (PatternTotals{}) {
		t.Errorf("PatternTotals of none = %+v, %v", got, err)
	}
	dayAgo := now.Add(-24 * time.Hour)
	addPatterns(t, s,
		Pattern{ID: "a", Level: "error", FirstSeen: now},
		Pattern{ID: "b", Level: "warn", FirstSeen: dayAgo},
		Pattern{ID: "c", FirstSeen: dayAgo.Add(-time.Second)},
		Pattern{ID: "d", Level: "info", FirstSeen: now, Silent: true})
	setMuted(t, s, "c", true, now)
	want := PatternTotals{Total: 4, WithLevel: 3, Muted: 1, New24h: 3}
	if got, err := s.PatternTotals(t.Context(), now); err != nil || got != want {
		t.Errorf("PatternTotals = %+v, %v, want %+v", got, err, want)
	}
}

func TestNewPatternsHourly(t *testing.T) {
	s := open(t)
	for i, p := range []Pattern{
		{FirstSeen: now.Add(-time.Second)},
		{FirstSeen: now},
		{FirstSeen: now.Add(time.Hour - time.Second)},
		{FirstSeen: now.Add(time.Minute), Silent: true},
		{FirstSeen: now.Add(2 * time.Hour)},
		{FirstSeen: now.Add(3 * time.Hour)},
	} {
		p.ID = fmt.Sprint(i)
		addPatterns(t, s, p)
	}
	// Half past in a zone that is itself half an hour off: the whole hour is UTC's.
	from := now.Add(30 * time.Minute).In(time.FixedZone("", 5*3600+1800))
	for hours, want := range map[int][]int{3: {3, 0, 1}, 0: {}} {
		if got, err := s.NewPatternsHourly(t.Context(), from, hours); err != nil || !slices.Equal(got, want) {
			t.Errorf("NewPatternsHourly(%d) = %v, %v, want %v", hours, got, err, want)
		}
	}
}

func TestSetPatternState_ignored(t *testing.T) {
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
		if err := s.SetPatternState(t.Context(), "unknown", muteState(muted), now); !errors.Is(err, ErrNoPattern) {
			t.Errorf("SetPatternState(unknown, %v) = %v, want ErrNoPattern", muted, err)
		}
	}
}

func TestSetPatternState_ignoredlimit(t *testing.T) {
	s, later := open(t), now.Add(time.Hour)
	ps := testPatterns(MaxMutedPatterns + 1)
	addPatterns(t, s, ps...)
	for i := range MaxMutedPatterns {
		setMuted(t, s, ps[i].ID, true, now)
		ps[i].MutedAt = &now
	}
	over := ps[MaxMutedPatterns].ID
	if err := s.SetPatternState(t.Context(), over, StateIgnored, later); !errors.Is(err, ErrTooManyMuted) {
		t.Errorf("one mute too many = %v, want ErrTooManyMuted", err)
	}
	if err := s.SetPatternState(t.Context(), "unknown", StateIgnored, later); !errors.Is(err, ErrNoPattern) {
		t.Errorf("muting an unknown id at the limit = %v, want ErrNoPattern", err)
	}
	setMuted(t, s, ps[0].ID, true, later) // already muted: no slot needed
	wantAllPatterns(t, s, ps...)

	setMuted(t, s, ps[0].ID, false, later)
	setMuted(t, s, over, true, later)
	ps[0].MutedAt, ps[MaxMutedPatterns].MutedAt = nil, &later
	wantAllPatterns(t, s, ps...)
}

func TestSetPatternState_ignoredconcurrentAtLimit(t *testing.T) {
	const rivals = 4
	s := open(t)
	ps := testPatterns(MaxMutedPatterns - 1 + rivals)
	addPatterns(t, s, ps...)
	for _, p := range ps[rivals:] {
		setMuted(t, s, p.ID, true, now)
	}
	errs := make(chan error, rivals)
	for _, p := range ps[:rivals] {
		go func() { errs <- s.SetPatternState(t.Context(), p.ID, StateIgnored, now) }()
	}
	won := 0
	for range rivals {
		switch err := <-errs; {
		case err == nil:
			won++
		case !errors.Is(err, ErrTooManyMuted):
			t.Errorf("SetPatternState = %v, want ErrTooManyMuted", err)
		}
	}
	muted, err := s.MutedPatterns(t.Context())
	if err != nil || won != 1 || len(muted) != MaxMutedPatterns {
		t.Errorf("%d rivals got the last slot, %d muted, %v, want 1 and %d", won, len(muted), err, MaxMutedPatterns)
	}
}

func TestDeletePatterns_decided(t *testing.T) {
	s, before := open(t), now.Add(-time.Second)
	p := func(id, level string) Pattern { return Pattern{ID: id, Level: level, FirstSeen: before} }
	born := p("born-known", "error")
	born.KnownAt = &born.FirstSeen
	addPatterns(t, s, p("done", "error"), p("done-before", "error"), p("done-nolevel", ""), p("returned", "error"),
		p("known", "warn"), p("known-before", "warn"), p("known-info", "info"), born, p("new", "error"))
	for id, set := range map[string]struct {
		state PatternState
		at    time.Time
	}{"done": {StateDone, now}, "done-before": {StateDone, before.Add(-time.Hour)}, "done-nolevel": {StateDone, now},
		"returned": {StateDone, now}, "known": {StateKnown, now}, "known-before": {StateKnown, before.Add(-time.Hour)},
		"known-info": {StateKnown, now}} {
		if err := s.SetPatternState(t.Context(), id, set.state, set.at); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetPatternsReturned(t.Context(), []string{"returned"}, now); err != nil {
		t.Fatal(err)
	}
	got, err := s.DeletePatterns(t.Context(), []string{"done", "done-before", "done-nolevel", "returned", "known",
		"known-before", "known-info", "born-known", "new"}, before)
	slices.Sort(got)
	if want := []string{"born-known", "done-before", "known-before", "known-info", "new", "returned"}; err != nil || !slices.Equal(got, want) {
		t.Errorf("DeletePatterns = %q, %v, want %q", got, err, want)
	}
}

func TestDeletePatterns(t *testing.T) {
	s := open(t)
	ps := testPatterns(2*idChunk + 10)
	addPatterns(t, s, ps...)
	muted, notAsked := ps[0], ps[1]
	setMuted(t, s, muted.ID, true, now)
	muted.MutedAt = &now
	want := patternIDs(ps[2:])
	got, err := s.DeletePatterns(t.Context(), append([]string{"unknown", muted.ID, want[0]}, want...), now)
	if err != nil {
		t.Fatalf("DeletePatterns: %v", err)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("DeletePatterns = %d ids, want the %d unmuted known ones", len(got), len(want))
	}
	wantAllPatterns(t, s, muted, notAsked)
	for _, ids := range [][]string{nil, {"unknown", muted.ID, want[0]}} {
		if got, err := s.DeletePatterns(t.Context(), ids, now); err != nil || len(got) != 0 {
			t.Errorf("DeletePatterns(%q) = %q, %v, want none", ids, got, err)
		}
	}
	wantAllPatterns(t, s, muted, notAsked)
}
