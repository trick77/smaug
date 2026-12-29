package pattern

import (
	"context"
	"sync"
	"time"

	"github.com/trick77/smaug/internal/store"
)

// pruneGrace is how long after its last line a pattern is safe from Prune. A line just ingested may not be in the log
// store's answer yet, and a batch that got its ID from the registry is stored only after Assign returned: its lines
// must never end up with a pattern whose row is gone.
const pruneGrace = time.Hour

// returnGrace is how long after a problem was called done its lines still belong to it: the fix is being rolled out.
const returnGrace = time.Hour

// decisionKept is how long a problem called done or known is remembered without lines, however short the log store's
// retention. Not for ever: each one counts for MaxPerApp.
const decisionKept = 90 * 24 * time.Hour

// maxUnsaved is how far a pattern's last line may run ahead of its row before Assign writes it itself: a crash before the
// next Flush loses no more.
const maxUnsaved = 24 * time.Hour

// Candidate is what makes up a line's pattern before it has an ID.
type Candidate struct {
	App, Level, Template string
	Raw                  bool // the line is not in the common log format
	// Time is the line's own, no part of the pattern: an agent may deliver lines from before a problem was done late.
	Time time.Time
	// Arrival is how the pattern begins if it is new, no part of it either.
	Arrival Arrival
}

// Arrival is how a new pattern begins.
type Arrival struct {
	Silent bool // never announced
	Known  bool // no new problem
}

// Store keeps the patterns' rows; *store.Store is one.
type Store interface {
	AllPatterns(ctx context.Context) ([]store.Pattern, error)
	// AddPatterns stores all or none and leaves known ones as they are.
	AddPatterns(ctx context.Context, ps []store.Pattern) error
	// SetPatternsLastLine records all or none; an id without a row is no error.
	SetPatternsLastLine(ctx context.Context, last map[string]time.Time) error
	// DeletePatterns deletes all or none but the muted ones and those done or known since decided, and returns the ids
	// it deleted.
	DeletePatterns(ctx context.Context, ids []string, decided time.Time) ([]string, error)
	SetPatternState(ctx context.Context, id string, state store.PatternState, now time.Time) error
	RestoreReturned(ctx context.Context, id string, done, returned time.Time) error
	// SetPatternsReturned records all or none.
	SetPatternsReturned(ctx context.Context, ids []string, at time.Time) error
}

// Registry gives lines their pattern IDs and keeps every pattern it has given out in the Store. It holds the known IDs
// in memory: no ID is in there without its row. Safe for concurrent use.
type Registry struct {
	st  Store
	now func() time.Time

	mu    sync.Mutex // held across the Store's writes, so memory and rows change as one
	known map[string]entry
	count map[share]int // patterns, the overflow ones left out
}

// share is what MaxPerApp holds for: an app's patterns with a level and those without one. Only the first are announced,
// so the others, however many, must not send them to the overflow pattern, which never is.
type share struct {
	app     string
	leveled bool
}

type entry struct {
	share
	assigned time.Time // when a line last got this ID
	lastLine time.Time // the newest line's own time, never after the clock at its arrival
	saved    time.Time // the lastLine its row has
	// returnsAfter is the time after which a line means that the problem is back, zero for one that is not done. It
	// holds for the hub's clock too: an app's may run hours ahead.
	returnsAfter time.Time
}

// NewRegistry loads the patterns st has. They count as assigned now: when their last line came is not known.
func NewRegistry(ctx context.Context, st Store, now func() time.Time) (*Registry, error) {
	rows, err := st.AllPatterns(ctx)
	if err != nil {
		return nil, err
	}
	r := &Registry{st: st, now: now, known: make(map[string]entry, len(rows)), count: map[share]int{}}
	at := now()
	for _, p := range rows {
		e := entry{share: share{p.App, p.Level != ""}, assigned: at, lastLine: p.LastLineAt, saved: p.LastLineAt}
		if p.State() == store.StateDone {
			e.returnsAfter = p.DoneAt.Add(returnGrace)
		}
		r.add(p.ID, e)
	}
	return r, nil
}

// add takes an ID not known yet into the set.
func (r *Registry) add(id string, e entry) {
	r.known[id] = e
	if id != Overflow(e.app) {
		r.count[e.share]++
	}
}

// Assign returns the ID of each candidate, in order. New patterns are stored first; on an error none of them is known
// and no ID may be used. Past MaxPerApp an app's new patterns get its overflow ID. New ones begin as the Arrival of
// their first candidate says; the overflow one is always silent, it says nothing about what is new. A done one with a
// line from after its grace is a new problem again.
func (r *Registry) Assign(ctx context.Context, cands []Candidate) ([]string, error) {
	ids := make([]string, len(cands))
	for i, c := range cands {
		ids[i] = ID(c.App, c.Level, c.Template, c.Raw)
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	var rows []store.Pattern
	added := map[string]int{}   // the ids in rows, and where
	addedPer := map[share]int{} // the overflow ones left out
	var returned []string
	overdue := map[string]time.Time{} // the last lines too far ahead of their rows
	// seen reports whether id, the one of a line at a time, needs no new row.
	seen := func(id string, at time.Time) bool {
		if e, ok := r.known[id]; ok {
			if !e.returnsAfter.IsZero() && at.After(e.returnsAfter) && now.After(e.returnsAfter) {
				returned = append(returned, id)
			}
			e.assigned = now
			if at = earlier(at, now); at.After(e.lastLine) {
				e.lastLine = at
				if at.Sub(e.saved) > maxUnsaved {
					overdue[id] = at
				}
			}
			r.known[id] = e
			return true
		}
		i, ok := added[id]
		if at = earlier(at, now); ok && at.After(rows[i].LastLineAt) {
			rows[i].LastLineAt = at
		}
		return ok
	}
	for i, c := range cands {
		if seen(ids[i], c.Time) {
			continue
		}
		row := store.Pattern{ID: ids[i], App: c.App, Level: c.Level, Template: c.Template, Raw: c.Raw, FirstSeen: now,
			LastLineAt: earlier(c.Time, now), Silent: c.Arrival.Silent}
		if c.Arrival.Known {
			row.KnownAt = &now
		}
		of := share{c.App, c.Level != ""}
		if r.count[of]+addedPer[of] >= MaxPerApp {
			ids[i] = Overflow(c.App)
			if seen(ids[i], c.Time) {
				continue
			}
			row = store.Pattern{ID: ids[i], App: c.App, Template: OverflowTemplate, FirstSeen: now,
				LastLineAt: earlier(c.Time, now), Silent: true}
		} else {
			addedPer[of]++
		}
		added[row.ID] = len(rows)
		rows = append(rows, row)
	}
	if len(returned) > 0 {
		if err := r.st.SetPatternsReturned(ctx, returned, now); err != nil {
			return nil, err
		}
		for _, id := range returned {
			r.setReturnsAfter(id, time.Time{})
		}
	}
	if err := r.saveLastLines(ctx, overdue); err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return ids, nil
	}
	if err := r.st.AddPatterns(ctx, rows); err != nil {
		return nil, err
	}
	for _, p := range rows {
		r.add(p.ID, entry{share: share{p.App, p.Level != ""}, assigned: now, lastLine: p.LastLineAt,
			saved: p.LastLineAt})
	}
	return ids, nil
}

func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// Flush writes the last lines the rows do not have yet. On an error they are written by the next one.
func (r *Registry) Flush(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	last := map[string]time.Time{}
	for id, e := range r.known {
		if e.lastLine.After(e.saved) {
			last[id] = e.lastLine
		}
	}
	return r.saveLastLines(ctx, last)
}

// saveLastLines writes these last lines of known IDs. The caller holds mu.
func (r *Registry) saveLastLines(ctx context.Context, last map[string]time.Time) error {
	if len(last) == 0 {
		return nil
	}
	if err := r.st.SetPatternsLastLine(ctx, last); err != nil {
		return err
	}
	for id, at := range last {
		e := r.known[id]
		e.saved = at
		r.known[id] = e
	}
	return nil
}

// SetState puts a pattern into a state, with the Store's errors.
func (r *Registry) SetState(ctx context.Context, id string, state store.PatternState) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	if err := r.st.SetPatternState(ctx, id, state, now); err != nil {
		return err
	}
	switch {
	case state != store.StateDone:
		r.setReturnsAfter(id, time.Time{})
	case r.known[id].returnsAfter.IsZero(): // done twice keeps its first time, as its row does
		r.setReturnsAfter(id, now.Add(returnGrace))
	}
	return nil
}

// RestoreReturned takes back a decision about a problem that was done and had come back, with the Store's errors.
func (r *Registry) RestoreReturned(ctx context.Context, id string, done, returned time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.st.RestoreReturned(ctx, id, done, returned); err != nil {
		return err
	}
	r.setReturnsAfter(id, time.Time{})
	return nil
}

func (r *Registry) setReturnsAfter(id string, at time.Time) {
	if e, ok := r.known[id]; ok {
		e.returnsAfter = at
		r.known[id] = e
	}
}

// Prune deletes the patterns without lines and returns how many. alive lists the IDs that still have lines in the log
// store; it runs while lines are ingested, so what was assigned since it started stays, and so does what was assigned
// within pruneGrace. Muted and overflow patterns stay too, those done or known for decisionKept.
func (r *Registry) Prune(ctx context.Context, alive func(context.Context) ([]string, error)) (int, error) {
	started := r.now()
	ids, err := alive(ctx)
	if err != nil {
		return 0, err
	}
	living := make(map[string]bool, len(ids))
	for _, id := range ids {
		living[id] = true
	}

	return r.deleteDead(ctx, func(id string, e entry) bool { return !living[id] && e.assigned.Before(started) })
}

// PruneBefore is Prune by the patterns' own last lines, for when the log store cannot say which have lines: it deletes
// those whose last line is older than before, and spares what Prune spares.
func (r *Registry) PruneBefore(ctx context.Context, before time.Time) (int, error) {
	return r.deleteDead(ctx, func(_ string, e entry) bool { return e.lastLine.Before(before) })
}

// deleteDead deletes the patterns that are dead, but the overflow ones, those assigned within pruneGrace and those
// DeletePatterns leaves. It returns how many.
func (r *Registry) deleteDead(ctx context.Context, isDead func(id string, e entry) bool) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	oldest := r.now().Add(-pruneGrace)
	var dead []string
	for id, e := range r.known {
		if isDead(id, e) && e.assigned.Before(oldest) && id != Overflow(e.app) {
			dead = append(dead, id)
		}
	}
	if len(dead) == 0 {
		return 0, nil
	}
	deleted, err := r.st.DeletePatterns(ctx, dead, r.now().Add(-decisionKept))
	if err != nil {
		return 0, err
	}
	for _, id := range deleted {
		of := r.known[id].share
		delete(r.known, id)
		if r.count[of]--; r.count[of] == 0 {
			delete(r.count, of)
		}
	}
	return len(deleted), nil
}
