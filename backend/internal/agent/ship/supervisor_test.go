package ship

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/trick77/smaug/internal/agent/collect"
	"github.com/trick77/smaug/internal/agentwire"
)

func TestSupervisor_whereReadingStarts(t *testing.T) {
	known := agentwire.StreamCursors{Stderr: agentwire.Cursor{TS: line(7).TS, N: 2}}
	for name, tc := range map[string]struct {
		id       string
		backfill time.Duration
		wait     time.Duration // before the container appears
		after    agentwire.StreamCursors
		since    time.Duration // before the start; -1: none
	}{
		"known to the hub": {id: "known", backfill: time.Hour, after: known, since: -1},
		"unknown":          {id: "new", backfill: 24 * time.Hour, since: 24 * time.Hour},
		"backfill":         {id: "new", backfill: time.Hour, since: time.Hour},
		// What it wrote before the agent saw it is not from before the start.
		"no backfill, new container": {id: "new", wait: 10 * time.Second, since: 0},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				hub := &fakeHub{cursors: agentwire.Cursors{Containers: map[string]agentwire.StreamCursors{"known": known}}}
				rt := newRuntime()
				start := time.Now()
				if tc.wait == 0 {
					rt.set(state(tc.id, true))
				}
				launch(t, hub, rt, func(o *Options) { o.Backfill = tc.backfill })
				if tc.wait > 0 {
					rt.none(t, "before the container starts")
					time.Sleep(tc.wait)
					rt.set(state(tc.id, true))
					rt.events <- collect.Event{Action: "start", ID: tc.id}
				}
				want := collect.LogOptions{Follow: true, After: tc.after}
				if tc.since >= 0 {
					want.Since = start.Add(-tc.since)
				}
				got := rt.open(t, tc.id, true).opt
				if got.After != want.After || !got.Since.Equal(want.Since) {
					t.Errorf("options %+v, want %+v", got, want)
				}
			})
		})
	}
}

func TestSupervisor_waitsForTheCursors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hub, rt := &fakeHub{cursorErrs: []error{errDown, errDown}}, newRuntime(state("a", true))
		launch(t, hub, rt, nil)
		rt.none(t, "without cursors")
		time.Sleep(2 * time.Second) // the second attempt has failed too
		rt.none(t, "without cursors")
		if rt.looks() != 0 {
			t.Error("containers listed before the cursors are there")
		}
		time.Sleep(10 * time.Second)
		rt.open(t, "a", true)
	})
}

func TestSupervisor_excluded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		running, stopped := state("x", true), state("y", false)
		running.Excluded, stopped.Excluded = true, true
		rt := newRuntime(running, stopped, state("a", true))
		launch(t, &fakeHub{}, rt, nil)
		rt.open(t, "a", true)
		for _, e := range []collect.Event{{Action: "start", ID: "x"}, {Action: "die", ID: "x"}} {
			rt.events <- e
		}
		time.Sleep(2 * reconcileEvery)
		rt.none(t, "excluded")
	})
}

func TestSupervisor_stoppedContainers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rt := newRuntime(state("old", false))
		launch(t, &fakeHub{}, rt, nil)
		s := rt.open(t, "old", false)
		s.lines <- line(1)
		s.end <- nil
		looks := rt.looks()
		time.Sleep(3 * reconcileEvery)
		rt.none(t, "read once already")
		if rt.looks() <= looks {
			t.Fatal("no look since")
		}

		// One the agent has never seen alive: read at once, before it is removed.
		rt.set(state("old", false), state("job", false))
		rt.events <- collect.Event{Action: "die", ID: "job"}
		rt.open(t, "job", false).end <- nil
		rt.set(state("old", false))
		rt.events <- collect.Event{Action: "destroy", ID: "job"}
		time.Sleep(2 * reconcileEvery)
		rt.none(t, "all read")

		// While the events were away it may have run: read again, from where it was left.
		rt.broken <- io.EOF
		time.Sleep(eventsRetryFirst)
		if s := rt.open(t, "old", false); s.opt.After.Stdout != line(1).Pos() || !s.opt.Since.IsZero() {
			t.Errorf("read again with %+v", s.opt)
		}
	})
}

func TestSupervisor_restart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rt := newRuntime(state("a", true))
		launch(t, &fakeHub{}, rt, nil)
		s := rt.open(t, "a", true)
		s.lines <- line(1)
		s.lines <- agentwire.Line{TS: line(9).TS, N: 3, Stream: agentwire.StreamStderr}
		want := agentwire.StreamCursors{Stdout: line(1).Pos(), Stderr: agentwire.Cursor{TS: line(9).TS, N: 3}}

		rt.set(state("a", false))
		s.end <- nil
		rt.events <- collect.Event{Action: "die", ID: "a"}
		rt.none(t, "read to its end")

		rt.set(state("a", true))
		rt.events <- collect.Event{Action: "start", ID: "a"}
		s = rt.open(t, "a", true)
		if s.opt.After != want {
			t.Errorf("after %+v, want %+v", s.opt.After, want)
		}

		// Restarted and dead again before the first run's reader has ended: the second run is read all the same.
		rt.events <- collect.Event{Action: "die", ID: "a"}
		rt.events <- collect.Event{Action: "start", ID: "a"}
		rt.events <- collect.Event{Action: "die", ID: "a"}
		rt.set(state("a", false))
		s.end <- nil
		rt.open(t, "a", false).end <- nil
		time.Sleep(2 * reconcileEvery)
		rt.none(t, "all read")
	})
}

// A runtime that ends the stream of a running container at once is not asked in a tight loop.
func TestSupervisor_streamEndsWhileRunning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rt := newRuntime(state("a", true))
		launch(t, &fakeHub{}, rt, nil)
		s := rt.open(t, "a", true)
		for _, wait := range []time.Duration{readRetryFirst, 2 * readRetryFirst} {
			s.end <- nil
			rt.none(t, "at once")
			// Fake time: the synctest bubble's clock, no real waiting.
			time.Sleep(wait - time.Nanosecond)
			rt.none(t, "just before the wait is over")
			time.Sleep(time.Nanosecond)
			s = rt.open(t, "a", true)
		}
	})
}

func TestSupervisor_readerFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rt := newRuntime(state("a", true), state("b", true))
		p := launch(t, &fakeHub{}, rt, nil)
		fault := errors.New("status 501: the log driver does not support reading")
		status := func() string {
			synctest.Wait()
			errs, _ := p.Status()
			if errs["b"] != "" {
				t.Errorf("b has the error %q", errs["b"])
			}
			return errs["a"]
		}
		var s *session
		for _, s = range rt.opened() {
			if s.id == "a" {
				break
			}
		}
		if status() != "" {
			t.Fatalf("status %q before the fault", status())
		}
		for _, wait := range []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 40 * time.Second,
			time.Minute, time.Minute} {
			s.end <- fault
			failed := time.Now()
			if status() != fault.Error() {
				t.Fatalf("status %q after the fault", status())
			}
			time.Sleep(wait)
			if s = rt.open(t, "a", true); s.at.Sub(failed) != wait {
				t.Errorf("retried after %s, want %s", s.at.Sub(failed), wait)
			}
		}
		if n := strings.Count(p.log.String(), "level=WARN"); n != 1 {
			t.Errorf("%d warnings, want one for all attempts:\n%s", n, p.log)
		}
		s.lines <- line(1)
		if status() != "" {
			t.Errorf("status %q after a line", status())
		}

		// The next fault starts over with short waits; a silent log counts as readable once it stays connected.
		s.end <- fault
		if status() == "" {
			t.Fatal("the second fault is missing")
		}
		time.Sleep(readRetryFirst)
		rt.open(t, "a", true)
		if status() == "" {
			t.Error("cleared before there is a sign that it works")
		}
		time.Sleep(2 * reconcileEvery)
		if status() != "" {
			t.Errorf("status %q of a log that is being followed", status())
		}
	})
}

// A container that dies while its reader waits after a fault is read at once: it may be gone when the wait is over.
func TestSupervisor_diesWithoutReader(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rt := newRuntime(state("a", true))
		launch(t, &fakeHub{}, rt, nil)
		s := rt.open(t, "a", true)
		s.lines <- line(1)
		s.end <- errDown
		rt.none(t, "during the wait")
		rt.events <- collect.Event{Action: "die", ID: "a"}
		s = rt.open(t, "a", false)
		if s.opt.After.Stdout != line(1).Pos() {
			t.Errorf("after %+v", s.opt.After)
		}

		// The same when the die comes first.
		s.end <- nil
		rt.events <- collect.Event{Action: "start", ID: "a"}
		s = rt.open(t, "a", true)
		rt.events <- collect.Event{Action: "die", ID: "a"}
		s.end <- errDown
		rt.open(t, "a", false)
	})
}

func TestSupervisor_eventsBreak(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rt := newRuntime(state("a", true))
		p := launch(t, &fakeHub{}, rt, nil)
		rt.open(t, "a", true)
		rt.broken <- io.EOF
		rt.set(state("a", true), state("b", true)) // no event tells
		rt.none(t, "before the reconnect")
		time.Sleep(eventsRetryFirst)
		rt.open(t, "b", true)
		if rt.streams != 2 {
			t.Errorf("%d event streams, want 2", rt.streams)
		}
		rt.set(state("a", true), state("b", true), state("c", true))
		rt.events <- collect.Event{Action: "start", ID: "c"}
		rt.open(t, "c", true)
		if !strings.Contains(p.log.String(), "container events broke off") {
			t.Errorf("log:\n%s", p.log)
		}
	})
}

func TestSupervisor_listFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rt := newRuntime(state("a", true))
		rt.listErr = errDown
		launch(t, &fakeHub{}, rt, nil)
		rt.none(t, "without a list")
		rt.mu.Lock()
		rt.listErr = nil
		rt.mu.Unlock()
		time.Sleep(listRetry)
		rt.open(t, "a", true)
	})
}

func TestSupervisor_forgets(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hub := &fakeHub{cursors: agentwire.Cursors{Containers: map[string]agentwire.StreamCursors{"gone": {}}}}
		rt := newRuntime(state("a", true), state("b", true))
		p := New(Options{Hub: hub, Buffer: 1 << 20, Log: launch(t, hub, newRuntime(), nil).opt.Log})
		s := newSupervisor(rt, p, time.Now())
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { defer close(done); s.run(ctx) }()
		defer func() { cancel(); <-done }()

		readers := rt.opened()
		slices.SortFunc(readers, func(a, b *session) int { return strings.Compare(a.id, b.id) })
		if len(readers) != 2 || len(s.containers) != 2 || s.cursors != nil {
			t.Fatalf("readers %s, %d containers, cursors %v", describe(readers), len(s.containers), s.cursors)
		}
		readers[0].end <- errDown
		synctest.Wait()
		if errs, _ := p.Status(); errs["a"] == "" {
			t.Fatal("no error to forget")
		}
		rt.set()
		time.Sleep(reconcileEvery)
		synctest.Wait()
		// b's reader is still busy: it needs its container until it reports.
		if errs, _ := p.Status(); len(errs) != 0 || len(s.containers) != 1 || s.containers["b"] == nil {
			t.Errorf("left: errors %v, containers %v", errs, s.containers)
		}
		readers[1].end <- nil
		synctest.Wait()
		if len(s.containers) != 0 {
			t.Errorf("left: %v", s.containers)
		}
	})
}
