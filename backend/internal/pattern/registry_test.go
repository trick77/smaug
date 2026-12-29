package pattern

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/trick77/smaug/internal/store"
)

// spyStore is a real store that counts AddPatterns and fails on demand.
type spyStore struct {
	*store.Store
	adds                               int
	lasts                              int // calls of SetPatternsLastLine
	addErr, delErr, returnErr, lastErr error
}

func (s *spyStore) SetPatternsLastLine(ctx context.Context, last map[string]time.Time) error {
	s.lasts++
	if s.lastErr != nil {
		return s.lastErr
	}
	return s.Store.SetPatternsLastLine(ctx, last)
}

func (s *spyStore) SetPatternsReturned(ctx context.Context, ids []string, at time.Time) error {
	if s.returnErr != nil {
		return s.returnErr
	}
	return s.Store.SetPatternsReturned(ctx, ids, at)
}

func (s *spyStore) AddPatterns(ctx context.Context, ps []store.Pattern) error {
	s.adds++
	if s.addErr != nil {
		return s.addErr
	}
	return s.Store.AddPatterns(ctx, ps)
}

func (s *spyStore) DeletePatterns(ctx context.Context, ids []string, decided time.Time) ([]string, error) {
	if s.delErr != nil {
		return nil, s.delErr
	}
	return s.Store.DeletePatterns(ctx, ids, decided)
}

type registryFixture struct {
	t   *testing.T
	st  *spyStore
	reg *Registry
	now time.Time
}

func newRegistryFixture(t *testing.T, rows ...store.Pattern) *registryFixture {
	t.Helper()
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.AddPatterns(t.Context(), rows); err != nil {
		t.Fatal(err)
	}
	fx := &registryFixture{t: t, st: &spyStore{Store: st}, now: time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)}
	fx.load()
	return fx
}

// load builds the registry as a start of the hub does.
func (fx *registryFixture) load() {
	fx.t.Helper()
	reg, err := NewRegistry(fx.t.Context(), fx.st, func() time.Time { return fx.now })
	if err != nil {
		fx.t.Fatal(err)
	}
	fx.reg = reg
}

func (fx *registryFixture) assign(cands ...Candidate) []string {
	fx.t.Helper()
	ids, err := fx.reg.Assign(fx.t.Context(), cands)
	if err != nil || len(ids) != len(cands) {
		fx.t.Fatalf("Assign = %d ids, %v, want %d", len(ids), err, len(cands))
	}
	return ids
}

// prune runs Prune with these ids alive.
func (fx *registryFixture) prune(want int, alive ...string) {
	fx.t.Helper()
	n, err := fx.reg.Prune(fx.t.Context(), func(context.Context) ([]string, error) { return alive, nil })
	if err != nil || n != want {
		fx.t.Errorf("Prune = %d, %v, want %d", n, err, want)
	}
}

// rows is the stored patterns by id.
func (fx *registryFixture) rows() map[string]store.Pattern {
	fx.t.Helper()
	ps, err := fx.st.AllPatterns(fx.t.Context())
	if err != nil {
		fx.t.Fatal(err)
	}
	out := map[string]store.Pattern{}
	for _, p := range ps {
		out[p.ID] = p
	}
	return out
}

// wantConsistent checks that the known ids are the rows, and that the counters fit.
func (fx *registryFixture) wantConsistent() {
	fx.t.Helper()
	rows, count := fx.rows(), map[share]int{}
	for id, e := range fx.reg.known {
		if rows[id].App != e.app {
			fx.t.Errorf("id %s of %q is known, its row is %+v", id, e.app, rows[id])
		}
		if id != Overflow(e.app) {
			count[share{e.app, rows[id].Level != ""}]++
		}
	}
	if len(rows) != len(fx.reg.known) {
		fx.t.Errorf("%d rows, %d known", len(rows), len(fx.reg.known))
	}
	if fmt.Sprint(count) != fmt.Sprint(fx.reg.count) {
		fx.t.Errorf("count = %v, want %v", fx.reg.count, count)
	}
}

func cand(app string, n int) Candidate {
	return Candidate{App: app, Level: "warn", Template: fmt.Sprintf("t%d", n)}
}

func (c Candidate) id() string { return ID(c.App, c.Level, c.Template, c.Raw) }

func cands(app string, n int) []Candidate {
	out := make([]Candidate, n)
	for i := range out {
		out[i] = cand(app, i)
	}
	return out
}

func TestRegistry_assign(t *testing.T) {
	fx := newRegistryFixture(t)
	a, b := cand("flow", 1), Candidate{App: "pg", Template: "x <*>", Raw: true}
	if got, want := fx.assign(a, b, a), []string{a.id(), b.id(), a.id()}; !slices.Equal(got, want) {
		t.Errorf("ids = %v, want %v", got, want)
	}
	if fx.st.adds != 1 {
		t.Errorf("%d AddPatterns, want one for the call", fx.st.adds)
	}
	first := fx.now
	want := store.Pattern{ID: b.id(), App: "pg", Template: "x <*>", Raw: true, FirstSeen: first}
	if got := fx.rows()[b.id()]; got != want {
		t.Errorf("row = %+v, want %+v", got, want)
	}

	// Known ones are not written again, neither now nor after a restart.
	fx.now = fx.now.Add(time.Hour)
	fx.assign(b, a)
	fx.load()
	fx.assign(a, b)
	fx.assign()
	if got := fx.rows()[a.id()].FirstSeen; fx.st.adds != 1 || !got.Equal(first) {
		t.Errorf("%d AddPatterns, first seen %v, want 1 and %v", fx.st.adds, got, first)
	}
	fx.wantConsistent()
}

func TestRegistry_cap(t *testing.T) {
	fx := newRegistryFixture(t)
	fx.assign(cands("flow", MaxPerApp-1)...)
	last, over, over2 := cand("flow", MaxPerApp), cand("flow", MaxPerApp+1), cand("flow", MaxPerApp+2)
	other := cand("netra", 0)
	fx.st.adds = 0
	// Two new ones with room for one, the overflow one twice; another app is not concerned.
	want := []string{last.id(), Overflow("flow"), Overflow("flow"), other.id(), last.id()}
	if got := fx.assign(last, over, over2, other, last); !slices.Equal(got, want) {
		t.Errorf("ids = %v, want %v", got, want)
	}
	if fx.st.adds != 1 {
		t.Errorf("%d AddPatterns, want 1", fx.st.adds)
	}
	wantRow := store.Pattern{ID: Overflow("flow"), App: "flow", Template: OverflowTemplate, FirstSeen: fx.now, Silent: true}
	if got := fx.rows()[Overflow("flow")]; got != wantRow {
		t.Errorf("overflow row = %+v, want %+v", got, wantRow)
	}
	for range 2 { // the second time after a restart
		if got := fx.assign(over, last); got[0] != Overflow("flow") || got[1] != last.id() {
			t.Errorf("ids at the cap = %v", got)
		}
		if n := fx.reg.count[share{"flow", true}]; fx.st.adds != 1 || n != MaxPerApp {
			t.Errorf("%d AddPatterns, %d patterns counted, want 1 and %d", fx.st.adds, n, MaxPerApp)
		}
		fx.wantConsistent()
		fx.load()
	}
}

// An app full of patterns without a level, as its raw lines all were before their level was read, still gets its errors
// told apart. Its patterns without a level stay limited.
func TestRegistry_capWithoutLevel(t *testing.T) {
	old := make([]store.Pattern, MaxPerApp)
	for i := range old {
		c := Candidate{App: "pg", Template: fmt.Sprintf("t%d", i), Raw: true}
		old[i] = store.Pattern{ID: c.id(), App: c.App, Template: c.Template, Raw: true, Silent: true}
	}
	fx := newRegistryFixture(t, old...)
	leveled := Candidate{App: "pg", Level: "error", Template: "t0", Raw: true}
	for range 2 { // the second time after a restart
		got := fx.assign(leveled, Candidate{App: "pg", Template: "new", Raw: true})
		if want := []string{leveled.id(), Overflow("pg")}; !slices.Equal(got, want) {
			t.Errorf("ids = %v, want %v", got, want)
		}
		fx.wantConsistent()
		fx.load()
	}
	fx.now = fx.now.Add(2 * pruneGrace)
	fx.prune(MaxPerApp + 1)
	fx.wantConsistent()
}

// The first line decides for good: a pattern first seen silently is known, whoever logs it next.
func TestRegistry_silent(t *testing.T) {
	fx := newRegistryFixture(t)
	quiet, loud := cand("flow", 0), cand("flow", 1)
	for _, silent := range []bool{true, false} {
		quiet.Arrival.Silent = silent
		fx.assign(quiet)
	}
	for _, silent := range []bool{false, true} {
		loud.Arrival.Silent, quiet.Arrival.Silent = silent, silent
		fx.assign(loud, quiet)
	}
	if rows := fx.rows(); !rows[quiet.id()].Silent || rows[loud.id()].Silent {
		t.Errorf("rows = %+v, want only %s silent", rows, quiet.id())
	}
}

func TestRegistry_storeFails(t *testing.T) {
	fx := newRegistryFixture(t)
	known, fresh := cand("flow", 0), cand("flow", 1)
	fx.assign(known)
	fx.st.addErr = errors.New("disk full")
	for range 2 {
		if ids, err := fx.reg.Assign(t.Context(), []Candidate{known, fresh}); !errors.Is(err, fx.st.addErr) || ids != nil {
			t.Errorf("Assign = %v, %v, want the store's error", ids, err)
		}
		fx.wantConsistent()
	}
	fx.assign(known) // needs no write
	fx.st.addErr = nil
	fx.assign(fresh)
	if _, ok := fx.rows()[fresh.id()]; !ok || fx.st.adds != 4 {
		t.Errorf("row stored = %v after %d AddPatterns, want it with the 4th", ok, fx.st.adds)
	}
	fx.wantConsistent()

	if err := fx.st.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := NewRegistry(t.Context(), fx.st, time.Now); err == nil {
		t.Error("NewRegistry without a database: no error")
	}
}

func TestRegistry_prune(t *testing.T) {
	fx := newRegistryFixture(t)
	dead, muted, living, late := cand("flow", 0), cand("flow", 1), cand("flow", 2), cand("flow", 3)
	fx.assign(dead, muted, living, late)
	if err := fx.reg.SetState(t.Context(), muted.id(), store.StateIgnored); err != nil {
		t.Fatal(err)
	}
	fx.now = fx.now.Add(pruneGrace)
	fx.prune(0, living.id()) // just within the grace
	fx.now = fx.now.Add(time.Second)

	down := errors.New("down")
	if n, err := fx.reg.Prune(t.Context(), func(context.Context) ([]string, error) { return nil, down }); n != 0 || !errors.Is(err, down) {
		t.Errorf("Prune without the log store = %d, %v", n, err)
	}
	fx.st.delErr = errors.New("disk full")
	if n, err := fx.reg.Prune(t.Context(), func(context.Context) ([]string, error) { return nil, nil }); n != 0 || !errors.Is(err, fx.st.delErr) {
		t.Errorf("Prune without the database = %d, %v", n, err)
	}
	fx.st.delErr = nil
	if len(fx.rows()) != 4 {
		t.Errorf("%d rows after failed runs, want 4", len(fx.rows()))
	}
	fx.wantConsistent()

	// A line of late arrives while the log store counts, and the count takes longer than the grace.
	n, err := fx.reg.Prune(t.Context(), func(context.Context) ([]string, error) {
		fx.assign(late)
		fx.now = fx.now.Add(2 * pruneGrace)
		return []string{living.id()}, nil
	})
	if err != nil || n != 1 {
		t.Errorf("Prune = %d, %v, want 1", n, err)
	}
	rows := fx.rows()
	if _, ok := rows[dead.id()]; ok || len(rows) != 3 {
		t.Errorf("rows = %v, want all but %s", rows, dead.id())
	}
	fx.wantConsistent()

	// The muted one stays known, the deleted one gets a new row.
	adds := fx.st.adds
	if fx.assign(muted); fx.st.adds != adds {
		t.Error("the muted pattern was written again")
	}
	fx.assign(dead)
	if got := fx.rows()[dead.id()]; !got.FirstSeen.Equal(fx.now) {
		t.Errorf("the deleted pattern's new row = %+v", got)
	}
	fx.wantConsistent()
}

// The patterns of an earlier run of the hub count as just assigned: when their last line came is not known.
func TestRegistry_pruneAfterRestart(t *testing.T) {
	old := cand("flow", 0)
	fx := newRegistryFixture(t, store.Pattern{ID: old.id(), App: "flow", Level: "warn", Template: old.Template,
		FirstSeen: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)})
	fx.now = fx.now.Add(pruneGrace)
	fx.prune(0)
	fx.now = fx.now.Add(time.Second)
	fx.prune(1)
	if len(fx.reg.known) != 0 || len(fx.reg.count) != 0 {
		t.Errorf("still in memory: %v, %v", fx.reg.known, fx.reg.count)
	}
}

// at is c with a line of that time.
func (c Candidate) at(t time.Time) Candidate {
	c.Time = t
	return c
}

func (fx *registryFixture) flush() {
	fx.t.Helper()
	if err := fx.reg.Flush(fx.t.Context()); err != nil {
		fx.t.Fatal(err)
	}
}

func (fx *registryFixture) wantLastLine(when, id string, want time.Time) {
	fx.t.Helper()
	if got := fx.rows()[id].LastLineAt; !got.Equal(want) {
		fx.t.Errorf("%s: last line at %v, want %v", when, got, want)
	}
}

func TestRegistry_lastLine(t *testing.T) {
	fx := newRegistryFixture(t)
	a, start := cand("flow", 0), fx.now
	// The newest of its first batch, whatever the order; a clock that runs ahead does not count.
	fx.assign(a.at(start.Add(-2*time.Hour)), a.at(start.Add(-time.Hour)), a.at(start.Add(-3*time.Hour)))
	fx.wantLastLine("new", a.id(), start.Add(-time.Hour))
	ahead := cand("flow", 1)
	fx.assign(ahead.at(start.Add(time.Hour)))
	fx.wantLastLine("new and ahead", ahead.id(), start)

	fx.now = start.Add(2 * time.Hour)
	fx.assign(a.at(start.Add(time.Hour)), a.at(start), ahead.at(start.Add(9*time.Hour)))
	fx.wantLastLine("not flushed", a.id(), start.Add(-time.Hour))
	fx.st.lastErr = errors.New("disk full")
	if err := fx.reg.Flush(t.Context()); !errors.Is(err, fx.st.lastErr) {
		t.Errorf("Flush = %v, want the store's error", err)
	}
	fx.st.lastErr = nil
	fx.flush() // what failed is written now
	fx.wantLastLine("flushed", a.id(), start.Add(time.Hour))
	fx.wantLastLine("flushed and ahead", ahead.id(), fx.now)
	lasts := fx.st.lasts
	fx.load()
	fx.assign(a.at(start))
	if fx.flush(); fx.st.lasts != lasts {
		t.Error("written again with nothing new")
	}
}

// A last line far ahead of its row is written at once, in however many steps it got there.
func TestRegistry_lastLineJumps(t *testing.T) {
	fx := newRegistryFixture(t)
	a, start := cand("flow", 0), fx.now
	fx.assign(a.at(start))
	fx.now = start.Add(48 * time.Hour)
	fx.assign(a.at(start.Add(maxUnsaved)))
	if fx.st.lasts != 0 {
		t.Error("a day ahead was written")
	}
	late := start.Add(maxUnsaved + time.Hour)
	fx.st.lastErr = errors.New("disk full")
	for range 2 {
		if ids, err := fx.reg.Assign(t.Context(), []Candidate{a.at(late)}); !errors.Is(err, fx.st.lastErr) || ids != nil {
			t.Errorf("Assign = %v, %v, want the store's error", ids, err)
		}
		// The retry of the same batch must not take it for written.
		late = late.Add(time.Second)
	}
	fx.st.lastErr = nil
	fx.assign(a.at(late))
	fx.wantLastLine("over a day ahead", a.id(), late)
}

func TestRegistry_pruneBefore(t *testing.T) {
	fx := newRegistryFixture(t)
	start := fx.now
	old, muted, done, recent, late := cand("flow", 0), cand("flow", 1), cand("flow", 2), cand("flow", 3), cand("flow", 4)
	fx.assign(old.at(start), muted.at(start), done.at(start), recent.at(start), late.at(start))
	overflow := store.Pattern{ID: Overflow("flow"), App: "flow", Template: OverflowTemplate, FirstSeen: start, LastLineAt: start}
	if err := fx.st.Store.AddPatterns(t.Context(), []store.Pattern{overflow}); err != nil {
		t.Fatal(err)
	}
	for id, state := range map[string]store.PatternState{muted.id(): store.StateIgnored, done.id(): store.StateDone} {
		if err := fx.reg.SetState(t.Context(), id, state); err != nil {
			t.Fatal(err)
		}
	}
	fx.now = start.Add(10 * 24 * time.Hour)
	before := start.Add(time.Second)
	fx.assign(recent.at(before))
	fx.flush()
	fx.load() // the last lines outlive a restart
	pruneBefore := func(want int) {
		t.Helper()
		if n, err := fx.reg.PruneBefore(t.Context(), before); err != nil || n != want {
			t.Errorf("PruneBefore = %d, %v, want %d", n, err, want)
		}
		fx.wantConsistent()
	}
	pruneBefore(0) // all count as just assigned
	fx.now = fx.now.Add(2 * pruneGrace)
	fx.assign(late.at(start)) // an old line that just came
	fx.st.delErr = errors.New("disk full")
	if n, err := fx.reg.PruneBefore(t.Context(), before); n != 0 || !errors.Is(err, fx.st.delErr) {
		t.Errorf("PruneBefore without the database = %d, %v", n, err)
	}
	fx.st.delErr = nil
	pruneBefore(1)
	if rows := fx.rows(); len(rows) != 5 || rows[old.id()].ID != "" {
		t.Errorf("rows = %v, want all but %s", rows, old.id())
	}
}

func TestRegistry_pruneFreesTheCap(t *testing.T) {
	fx := newRegistryFixture(t)
	fx.assign(cands("flow", MaxPerApp+1)...) // the last one overflows
	fx.now = fx.now.Add(2 * pruneGrace)
	fx.prune(MaxPerApp)
	if rows := fx.rows(); len(rows) != 1 || rows[Overflow("flow")].App != "flow" {
		t.Errorf("%d rows, want the overflow one only", len(rows))
	}
	fx.wantConsistent()
	fresh := cands("flow", MaxPerApp+1)
	ids := fx.assign(fresh...)
	if ids[MaxPerApp-1] != fresh[MaxPerApp-1].id() || ids[MaxPerApp] != Overflow("flow") {
		t.Errorf("the last ids after the prune = %v", ids[MaxPerApp-1:])
	}
	fx.wantConsistent()
}

// Whatever order Assign and Prune come in, no id is known without its row.
func TestRegistry_concurrent(t *testing.T) {
	fx := newRegistryFixture(t)
	// Each look at the clock is a grace later, so nearly everything is old enough to go.
	var ticks atomic.Int64
	reg, err := NewRegistry(t.Context(), fx.st.Store, func() time.Time {
		return fx.now.Add(time.Duration(ticks.Add(1)) * 2 * pruneGrace)
	})
	if err != nil {
		t.Fatal(err)
	}
	fx.reg = reg
	const workers, rounds = 4, 25
	var wg sync.WaitGroup
	for w := range workers {
		wg.Go(func() {
			for i := range rounds {
				cs := []Candidate{cand("flow", i%5), cand("netra", w)}
				ids, err := reg.Assign(t.Context(), cs)
				if err != nil || !slices.Equal(ids, []string{cs[0].id(), cs[1].id()}) {
					t.Errorf("Assign = %v, %v", ids, err)
				}
			}
		})
		wg.Go(func() {
			for range rounds {
				if _, err := reg.Prune(t.Context(), func(context.Context) ([]string, error) { return nil, nil }); err != nil {
					t.Errorf("Prune: %v", err)
				}
			}
		})
	}
	wg.Wait()
	fx.wantConsistent()
	// Whatever is known now or not: an id handed out has its row.
	for _, id := range fx.assign(cands("flow", 5)...) {
		if _, ok := fx.rows()[id]; !ok {
			t.Errorf("%s was assigned and has no row", id)
		}
	}
	fx.wantConsistent()
}
