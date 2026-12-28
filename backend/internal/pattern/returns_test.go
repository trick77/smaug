package pattern

import (
	"errors"
	"testing"
	"time"

	"github.com/trick77/smaug/internal/store"
)

// A line returns a done problem by its own time, more than the grace after that; how late it arrives does not matter.
func TestRegistry_returns(t *testing.T) {
	fx := newRegistryFixture(t)
	c := cand("flow", 0)
	fx.assign(c)
	done := fx.now
	state := func() store.PatternState { return fx.rows()[c.id()].State() }
	set := func(s store.PatternState) {
		t.Helper()
		if err := fx.reg.SetState(t.Context(), c.id(), s); err != nil || state() != s {
			t.Fatalf("SetState(%s) = %v, it is %s", s, err, state())
		}
	}
	at := func(d time.Duration) Candidate {
		c := c
		c.Time = done.Add(d)
		return c
	}
	set(store.StateDone)
	fx.now = fx.now.Add(5 * time.Hour)
	set(store.StateDone) // again: the first time counts
	for range 2 {        // the second time after a restart
		fx.assign(at(-time.Hour), at(returnGrace))
		if state() != store.StateDone {
			t.Fatalf("back with a line from within the grace: %+v", fx.rows()[c.id()])
		}
		fx.load()
	}
	late := at(returnGrace + time.Second)
	now := fx.now
	fx.now = done.Add(returnGrace)
	if fx.assign(late); state() != store.StateDone {
		t.Error("an app whose clock is ahead brought it back within the grace")
	}
	fx.now = now
	fx.assign(late, late)
	if p := fx.rows()[c.id()]; p.State() != store.StateNew || p.ReturnedAt == nil || !p.ReturnedAt.Equal(fx.now) {
		t.Errorf("after a later line = %+v, want it back at %v", p, fx.now)
	}
	back := *fx.rows()[c.id()].ReturnedAt
	set(store.StateDone)
	if err := fx.reg.RestoreReturned(t.Context(), c.id(), done, back); err != nil {
		t.Fatal(err)
	}
	if p := fx.rows()[c.id()]; p.State() != store.StateNew || !p.DoneAt.Equal(done) || !p.ReturnedAt.Equal(back) {
		t.Errorf("restored = %+v", p)
	}
	fx.now = fx.now.Add(24 * time.Hour)
	if fx.assign(at(48 * time.Hour)); !fx.rows()[c.id()].ReturnedAt.Equal(back) {
		t.Error("a restored one came back again")
	}
	if err := fx.reg.RestoreReturned(t.Context(), "unknown", done, back); !errors.Is(err, store.ErrNoPattern) {
		t.Errorf("RestoreReturned of an unknown one = %v", err)
	}
	for _, s := range []store.PatternState{store.StateKnown, store.StateIgnored, store.StateNew} {
		set(store.StateDone)
		set(s)
		fx.now = fx.now.Add(24 * time.Hour)
		later := c
		later.Time = fx.now
		fx.assign(later)
		if state() != s {
			t.Errorf("a line made a %s one %s", s, state())
		}
	}
	if err := fx.reg.SetState(t.Context(), "unknown", store.StateDone); !errors.Is(err, store.ErrNoPattern) {
		t.Errorf("SetState of an unknown one = %v", err)
	}
}

func TestRegistry_returnNotSaved(t *testing.T) {
	fx := newRegistryFixture(t)
	c := cand("flow", 0)
	fx.assign(c)
	if err := fx.reg.SetState(t.Context(), c.id(), store.StateDone); err != nil {
		t.Fatal(err)
	}
	fx.now = fx.now.Add(2 * returnGrace)
	c.Time = fx.now
	fx.st.returnErr = errors.New("disk full")
	if ids, err := fx.reg.Assign(t.Context(), []Candidate{c, cand("flow", 1)}); !errors.Is(err, fx.st.returnErr) || ids != nil {
		t.Errorf("Assign = %v, %v, want the store's error", ids, err)
	}
	fx.st.returnErr = nil
	if fx.assign(c); fx.rows()[c.id()].State() != store.StateNew {
		t.Error("the next batch did not bring it back")
	}
}

func TestRegistry_known(t *testing.T) {
	fx := newRegistryFixture(t)
	c := cand("flow", 0)
	c.Arrival.Known = true
	fx.assign(c)
	if p := fx.rows()[c.id()]; p.State() != store.StateKnown || !p.KnownAt.Equal(fx.now) {
		t.Errorf("row = %+v, want it known", p)
	}
}

// Each candidate of a call brings its own Arrival, and it is no part of the id.
func TestRegistry_mixedArrivals(t *testing.T) {
	fx := newRegistryFixture(t)
	quiet, fresh := cand("docker.service", 0), cand("flow", 0)
	quiet.Arrival = Arrival{Silent: true, Known: true}
	fx.assign(fresh, quiet)
	rows := fx.rows()
	if p := rows[quiet.id()]; p.State() != store.StateKnown || !p.Silent {
		t.Errorf("row = %+v, want it known and silent", p)
	}
	if p := rows[fresh.id()]; p.State() != store.StateNew || p.Silent {
		t.Errorf("row = %+v, want it new and not silent", p)
	}
}
