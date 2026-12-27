// Package meter counts what the hub does, in intervals of fixed length, and saves each one when it ends. The counts
// live in memory until then: one write per interval instead of one per batch.
package meter

import (
	"context"
	"log/slog"
	"math"
	"math/bits"
	"slices"
	"sync"
	"time"

	"github.com/trick77/smaug/internal/store"
)

const (
	// Interval is what one sample covers. Intervals begin at its multiples since the unix epoch, so a restart goes on in
	// the same one.
	Interval = 10 * time.Minute
	// Buckets is how many delay buckets there are: 16 bounded ones and the overflow.
	Buckets = 17

	firstBound = 100 * time.Millisecond
	// maxPending is how many samples wait for a database that refuses them: a day's.
	maxPending = 144
	// saveTimeout bounds one flush, storeBytesTimeout one reading of the size: a log store that hangs must not end the
	// measuring.
	saveTimeout       = 5 * time.Second
	storeBytesTimeout = 30 * time.Second
)

// Bound is the longest delay bucket i holds, for i < Buckets-1: 100 ms, doubled with each bucket, up to 3276.8 s. The
// last bucket has none.
func Bound(i int) time.Duration { return firstBound << i }

// Tally is what one accepted batch adds. Its owner fills it without a lock.
type Tally struct {
	Lines, Duplicates, ECS, Raw, Masked int64
	// Delay counts the lines per delay bucket.
	Delay [Buckets]int64
}

// Observe counts one line's delay. One below 0 (the host's clock is ahead) counts as 0.
func (t *Tally) Observe(delay time.Duration) {
	// Up to 100 ms the quotient is 0, its bit length then grows by one with each doubling.
	i := bits.Len64(uint64((max(delay, 1) - 1) / firstBound))
	t.Delay[min(i, Buckets-1)]++
}

// Quantile reads q (0 < q <= 1) from delay counts, one batch's or the sum of many samples': the bound of the bucket it
// falls in. over = it fell into the overflow, d is then the highest bound. ok = false when counts hold no line.
func Quantile(counts []int64, q float64) (d time.Duration, over, ok bool) {
	var total int64
	for _, n := range counts {
		total += n
	}
	if total == 0 {
		return 0, false, false
	}
	rank := min(max(int64(math.Ceil(q*float64(total))), 1), total)
	for i, n := range counts[:min(len(counts), Buckets-1)] {
		if rank -= n; rank <= 0 {
			return Bound(i), false, true
		}
	}
	return Bound(Buckets - 2), true, true
}

// Saver keeps the samples. It adds to what it has of the same interval.
type Saver interface {
	AddStatSample(ctx context.Context, s store.StatSample) error
}

// Options are what a Meter needs.
type Options struct {
	Store Saver
	// Now is the clock, nil = time.Now.
	Now func() time.Time
	// StoreBytes reads the log store's size when an interval ends; nil or ok = false leaves it unset. Called outside the
	// meter's lock.
	StoreBytes func(ctx context.Context) (bytes int64, ok bool)
	Log        *slog.Logger
}

// Meter counts; safe for concurrent use.
type Meter struct {
	o Options

	// saving is held for writing from before a sample is written until it has left pending, and by Unsaved for reading.
	// Taken before mu.
	saving sync.RWMutex

	mu  sync.Mutex
	cur store.StatSample // the running interval
	// pending are ended intervals not saved yet, the oldest first. One being written stays until that succeeded.
	pending []store.StatSample
}

// New returns a Meter that counts from now on; Run saves what it counts.
func New(o Options) *Meter {
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Meter{o: o, cur: emptySample(intervalOf(o.Now()))}
}

// intervalOf is the start of the interval t lies in. Truncate counts from the year 1, whole days before the epoch.
func intervalOf(t time.Time) time.Time { return t.UTC().Truncate(Interval) }

func emptySample(start time.Time) store.StatSample {
	return store.StatSample{Time: start, DelayCounts: make([]int64, Buckets)}
}

// Accepted counts one accepted batch with its lines.
func (m *Meter) Accepted(t Tally) {
	m.count(func(s *store.StatSample) {
		s.BatchesOK++
		s.Lines += t.Lines
		s.Duplicates += t.Duplicates
		s.ECS += t.ECS
		s.Raw += t.Raw
		s.Masked += t.Masked
		for i, n := range t.Delay {
			s.DelayCounts[i] += n
		}
	})
}

// Refused counts one batch refused for good.
func (m *Meter) Refused() {
	m.count(func(s *store.StatSample) { s.BatchesRefused++ })
}

// Requested counts one request of an agent.
func (m *Meter) Requested() {
	m.count(func(s *store.StatSample) { s.Requests++ })
}

// Notified counts deliveries of notifications.
func (m *Meter) Notified(sent, failed int) {
	m.count(func(s *store.StatSample) {
		s.NotifySent += int64(sent)
		s.NotifyFailed += int64(failed)
	})
}

// Unsaved calls read, which reads the saved samples, and returns a copy of those that were not saved then, the oldest
// first: the ended intervals still waiting, then the running one if anything was counted in it. No save runs meanwhile,
// so each count is in exactly one of the two. Without that no order of the two reads is safe: with the saved ones first,
// a save in between is missing in both, the other way round it is in both. It waits for a running save, saveTimeout at
// most. An error is read's.
func (m *Meter) Unsaved(read func() error) ([]store.StatSample, error) {
	m.saving.RLock()
	defer m.saving.RUnlock()
	if err := read(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.roll()
	out := slices.Clone(m.pending)
	if counted(&m.cur) {
		out = append(out, m.cur)
	}
	for i := range out {
		out[i].DelayCounts = slices.Clone(out[i].DelayCounts)
	}
	return out, nil
}

// counted reports whether s counts anything. Lines come only with a batch.
func counted(s *store.StatSample) bool {
	return s.Requests != 0 || s.BatchesOK != 0 || s.BatchesRefused != 0 || s.NotifySent != 0 || s.NotifyFailed != 0
}

// count calls add with the interval the clock says, under the lock.
func (m *Meter) count(add func(s *store.StatSample)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.roll()
	add(&m.cur)
}

// roll ends the running interval if the clock has left it: Run may be late, or busy with a flush. The caller holds the
// lock.
func (m *Meter) roll() {
	if start := intervalOf(m.o.Now()); !start.Equal(m.cur.Time) {
		m.end(start)
	}
}

// end makes the running interval pending, unless nothing was counted, and begins the one at next. The caller holds the
// lock.
func (m *Meter) end(next time.Time) {
	if counted(&m.cur) {
		m.pend(m.cur)
	}
	m.cur = emptySample(next)
}

// pend appends to pending and drops the oldest beyond maxPending. The caller holds the lock.
func (m *Meter) pend(s store.StatSample) {
	m.pending = append(m.pending, s)
	m.pending = slices.Delete(m.pending, 0, max(len(m.pending)-maxPending, 0))
}

// Run saves every interval when it ends, and the running one when ctx ends; it returns then. What is counted later is
// lost.
func (m *Meter) Run(ctx context.Context) {
	for {
		now := m.o.Now()
		running := intervalOf(now)
		timer := time.NewTimer(running.Add(Interval).Sub(now))
		select {
		case <-ctx.Done():
			timer.Stop()
			m.mu.Lock()
			m.roll()
			m.end(m.cur.Time)
			m.mu.Unlock()
			m.flush(ctx)
			return
		case <-timer.C:
		}
		boundary := intervalOf(m.o.Now())
		if !boundary.After(running) {
			continue // the clock was set back meanwhile
		}
		size := m.storeBytes(ctx)
		m.mu.Lock()
		m.roll()
		if size != nil {
			m.setStoreBytes(boundary.Add(-Interval), size)
		}
		m.mu.Unlock()
		m.flush(ctx)
	}
}

// storeBytes is the log store's size, nil when it cannot be read.
func (m *Meter) storeBytes(ctx context.Context) *int64 {
	if m.o.StoreBytes == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, storeBytesTimeout)
	defer cancel()
	n, ok := m.o.StoreBytes(ctx)
	if !ok {
		return nil
	}
	return &n
}

// setStoreBytes sets the size of the ended interval that began at start, also of one in which nothing was counted: the
// size has a curve of its own. The caller holds the lock.
func (m *Meter) setStoreBytes(start time.Time, size *int64) {
	for i := range m.pending {
		if m.pending[i].Time.Equal(start) {
			m.pending[i].StoreBytes = size
			return
		}
	}
	s := emptySample(start)
	s.StoreBytes = size
	m.pend(s)
}

// flush saves what is pending, the oldest first. At the first failure it keeps the rest for the next flush.
func (m *Meter) flush(ctx context.Context) {
	// Not cancelled with ctx: a write cut off may have been made, and its retry would count twice.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), saveTimeout)
	defer cancel()
	for {
		left, err := m.saveOldest(ctx)
		if err != nil {
			m.o.Log.Warn("could not save the hub's measurements", "error", err, "pending", left)
			return
		}
		if left == 0 {
			return
		}
	}
}

// saveOldest saves the first pending sample, if any, and returns how many are left; one not saved stays.
func (m *Meter) saveOldest(ctx context.Context) (left int, err error) {
	m.saving.Lock()
	defer m.saving.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.pending) == 0 {
		return 0, nil
	}
	s := m.pending[0]
	// Counting goes on during the write.
	m.mu.Unlock()
	err = m.o.Store.AddStatSample(ctx, s)
	m.mu.Lock()
	// An interval that ended meanwhile may have pushed it out.
	if err == nil && len(m.pending) > 0 && m.pending[0].Time.Equal(s.Time) {
		m.pending = slices.Delete(m.pending, 0, 1)
	}
	return len(m.pending), err
}
