package meter

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"math"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/trick77/smaug/internal/store"
)

func TestObserve_bounds(t *testing.T) {
	for delay, want := range map[time.Duration]int{
		math.MinInt64:                0,
		-time.Second:                 0,
		0:                            0,
		100 * time.Millisecond:       0,
		100*time.Millisecond + 1:     1,
		200 * time.Millisecond:       1,
		200*time.Millisecond + 1:     2,
		3276800 * time.Millisecond:   15,
		3276800*time.Millisecond + 1: 16,
		math.MaxInt64:                16,
	} {
		var got, only Tally
		got.Observe(delay)
		only.Delay[want] = 1
		if got != only {
			t.Errorf("Observe(%d) = %v, want bucket %d", delay, got.Delay, want)
		}
	}
	if got := Bound(Buckets - 2); got != 3276800*time.Millisecond {
		t.Errorf("highest bound = %v", got)
	}
}

func TestObserve_noAllocation(t *testing.T) {
	var tally Tally
	if n := testing.AllocsPerRun(100, func() { tally.Observe(time.Second) }); n != 0 {
		t.Errorf("Observe allocates %v times", n)
	}
}

func TestQuantile(t *testing.T) {
	overflow := make([]int64, Buckets)
	overflow[0], overflow[Buckets-1] = 9, 1
	for _, tt := range []struct {
		name     string
		counts   []int64
		q        float64
		d        time.Duration
		over, ok bool
	}{
		{"nothing", nil, 0.5, 0, false, false},
		{"no line", make([]int64, Buckets), 0.5, 0, false, false},
		{"up to the bucket's last line", []int64{5, 0, 5}, 0.5, Bound(0), false, true},
		{"past it, over an empty bucket", []int64{5, 0, 5}, 0.51, Bound(2), false, true},
		{"all", []int64{5, 0, 5}, 1, Bound(2), false, true},
		{"one line", []int64{0, 1}, 0.01, Bound(1), false, true},
		{"below the overflow", overflow, 0.9, Bound(0), false, true},
		{"overflow", overflow, 0.95, Bound(15), true, true},
	} {
		if d, over, ok := Quantile(tt.counts, tt.q); d != tt.d || over != tt.over || ok != tt.ok {
			t.Errorf("%s: Quantile = %v, %v, %v, want %v, %v, %v", tt.name, d, over, ok, tt.d, tt.over, tt.ok)
		}
	}
}

// fixture is a running meter over a fake store. Its clock is the synctest bubble's, which begins at an interval's start.
type fixture struct {
	t     *testing.T
	m     *Meter
	start time.Time
	stop  func()

	mu     sync.Mutex
	logged bytes.Buffer
	err    error         // what the store answers
	block  chan struct{} // a save waits for it, nil = does not
	saved  []store.StatSample
	size   int64 // the log store's, 0 = cannot be read
}

func (fx *fixture) Write(p []byte) (int, error) {
	fx.mu.Lock()
	defer fx.mu.Unlock()
	return fx.logged.Write(p)
}

func (fx *fixture) AddStatSample(ctx context.Context, s store.StatSample) error {
	fx.mu.Lock()
	block := fx.block
	fx.mu.Unlock()
	if block != nil {
		<-block
	}
	fx.mu.Lock()
	defer fx.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if fx.err != nil {
		return fx.err
	}
	fx.saved = append(fx.saved, s)
	return nil
}

func (fx *fixture) storeBytes(context.Context) (int64, bool) {
	fx.m.Current() // hangs if the meter's lock is held
	fx.mu.Lock()
	defer fx.mu.Unlock()
	return fx.size, fx.size != 0
}

func (fx *fixture) set(change func()) {
	fx.mu.Lock()
	defer fx.mu.Unlock()
	change()
}

// run calls test in a bubble with a running meter.
func run(t *testing.T, test func(t *testing.T, fx *fixture)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		fx := &fixture{t: t, start: time.Now().UTC()}
		fx.m = New(Options{Store: fx, StoreBytes: fx.storeBytes, Log: slog.New(slog.NewTextHandler(fx, nil))})
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			fx.m.Run(ctx)
		}()
		fx.stop = func() {
			cancel()
			<-done
		}
		defer fx.stop()
		test(t, fx)
	})
}

// wait lets d pass and what happens in it end.
func wait(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

// sample is the sample of the i-th interval with n accepted batches of one line each.
func (fx *fixture) sample(i int, n int64) store.StatSample {
	s := emptySample(fx.start.Add(time.Duration(i) * Interval))
	s.BatchesOK, s.Lines, s.DelayCounts[0] = n, n, n
	return s
}

// wantSaved compares what was saved since the last call.
func (fx *fixture) wantSaved(when string, want ...store.StatSample) {
	fx.t.Helper()
	fx.mu.Lock()
	defer fx.mu.Unlock()
	if !reflect.DeepEqual(fx.saved, want) {
		fx.t.Errorf("%s: saved %+v, want %+v", when, fx.saved, want)
	}
	fx.saved = nil
}

func (fx *fixture) wantWarnings(when string, want int) {
	fx.t.Helper()
	fx.mu.Lock()
	defer fx.mu.Unlock()
	if got := strings.Count(fx.logged.String(), "level=WARN"); got != want {
		fx.t.Errorf("%s: %d warnings, want %d:\n%s", when, got, want, fx.logged.String())
	}
	fx.logged.Reset()
}

func oneLine() (t Tally) {
	t.Lines = 1
	t.Observe(0)
	return t
}

func TestRun_savesAtTheBoundary(t *testing.T) {
	run(t, func(t *testing.T, fx *fixture) {
		wait(3 * time.Minute)
		batch := Tally{Lines: 5, Duplicates: 1, ECS: 3, Raw: 2, Masked: 4}
		batch.Observe(time.Second)
		fx.m.Accepted(batch)
		fx.m.Accepted(oneLine())
		fx.m.Refused()
		fx.m.Notified(2, 1)
		want := store.StatSample{Time: fx.start, BatchesOK: 2, BatchesRefused: 1, Lines: 6, Duplicates: 1, ECS: 3, Raw: 2,
			Masked: 4, NotifySent: 2, NotifyFailed: 1, DelayCounts: make([]int64, Buckets)}
		want.DelayCounts[0], want.DelayCounts[4] = 1, 1
		current := fx.m.Current()
		if !reflect.DeepEqual(current, want) {
			t.Errorf("Current = %+v, want %+v", current, want)
		}
		current.DelayCounts[0] = 100 // a copy
		wait(7*time.Minute - 1)
		fx.wantSaved("before the boundary")
		fx.set(func() { fx.size = 4096 })
		wait(1)
		size := int64(4096)
		want.StoreBytes = &size
		fx.wantSaved("at the boundary", want)
		if got, want := fx.m.Current(), fx.sample(1, 0); !reflect.DeepEqual(got, want) {
			t.Errorf("Current after the boundary = %+v, want %+v", got, want)
		}
	})
}

func TestRun_nothingCounted(t *testing.T) {
	run(t, func(t *testing.T, fx *fixture) {
		wait(Interval)
		fx.wantSaved("without a size")
		size := int64(1)
		fx.set(func() { fx.size = size })
		wait(Interval)
		want := fx.sample(1, 0)
		want.StoreBytes = &size
		fx.wantSaved("with a size", want)
		fx.stop()
		fx.wantSaved("at the end")
	})
}

func TestRun_savesTheRunningIntervalAtTheEnd(t *testing.T) {
	run(t, func(t *testing.T, fx *fixture) {
		fx.set(func() { fx.size = 1 })
		wait(time.Minute)
		fx.m.Accepted(oneLine())
		fx.stop()
		fx.wantSaved("at the end, without the size", fx.sample(0, 1))
	})
}

func TestRun_retries(t *testing.T) {
	run(t, func(t *testing.T, fx *fixture) {
		fx.set(func() { fx.err = errors.New("disk full") })
		fx.m.Accepted(oneLine())
		wait(Interval)
		fx.wantWarnings("first failure", 1)
		fx.m.Accepted(oneLine())
		fx.m.Accepted(oneLine())
		wait(Interval)
		fx.wantWarnings("second failure, two samples", 1)
		fx.set(func() { fx.err = nil })
		wait(Interval)
		fx.wantSaved("once it works", fx.sample(0, 1), fx.sample(1, 2))
		wait(Interval)
		fx.stop()
		fx.wantSaved("later")
		fx.wantWarnings("later", 0)
	})
}

func TestRun_dropsTheOldest(t *testing.T) {
	run(t, func(t *testing.T, fx *fixture) {
		fx.set(func() { fx.err = errors.New("disk full") })
		for range maxPending + 2 {
			fx.m.Accepted(oneLine())
			wait(Interval)
		}
		fx.set(func() { fx.err = nil })
		wait(Interval)
		var want []store.StatSample
		for i := range maxPending {
			want = append(want, fx.sample(i+2, 1))
		}
		fx.wantSaved("once it works", want...)
	})
}

// A save that hangs over a boundary and then fails: what was counted meanwhile lies in the clock's interval, in order.
func TestRun_countsDuringAFlush(t *testing.T) {
	run(t, func(t *testing.T, fx *fixture) {
		block := make(chan struct{})
		fx.set(func() { fx.block = block })
		fx.m.Accepted(oneLine())
		wait(Interval)
		fx.m.Accepted(oneLine())
		wait(Interval)
		fx.m.Accepted(oneLine())
		fx.m.Accepted(oneLine())
		fx.wantSaved("while the save hangs")
		fx.set(func() { fx.block = nil })
		close(block) // the save's context has long ended
		synctest.Wait()
		fx.wantWarnings("the save", 1)
		wait(Interval)
		fx.wantSaved("the next flush", fx.sample(0, 1), fx.sample(1, 1), fx.sample(2, 2))
	})
}

func TestMeter_concurrent(t *testing.T) {
	run(t, func(t *testing.T, fx *fixture) {
		const writers, each = 8, 100
		var wg sync.WaitGroup
		for range writers {
			wg.Go(func() {
				for range each {
					fx.m.Accepted(oneLine())
					fx.m.Refused()
					fx.m.Current()
					time.Sleep(Interval / 20) // meets the flush at every boundary
				}
			})
		}
		wg.Wait()
		fx.stop()
		var got store.StatSample
		var starts []time.Time
		for _, s := range fx.saved {
			got.BatchesOK += s.BatchesOK
			got.BatchesRefused += s.BatchesRefused
			got.Lines += s.Lines
			starts = append(starts, s.Time)
		}
		if n := int64(writers * each); got.BatchesOK != n || got.BatchesRefused != n || got.Lines != n {
			t.Errorf("saved %+v, want %d of each", got, n)
		}
		if len(slices.CompactFunc(starts, time.Time.Equal)) != each/20 {
			t.Errorf("saved the intervals %v, want %d", starts, each/20)
		}
	})
}
