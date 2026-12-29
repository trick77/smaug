package ship

import (
	"context"
	"fmt"
	"io"
	"log/slog"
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

// Until the hub's cursors are there only a container it cannot know is read: at once, it may be gone soon.
func TestSupervisor_waitsForTheCursors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		known := agentwire.StreamCursors{Stdout: line(5).Pos()}
		hub := &fakeHub{cursors: agentwire.Cursors{Containers: map[string]agentwire.StreamCursors{"a": known}}}
		for range 6 { // 1 to 32 s apart: over a minute
			hub.cursorErrs = append(hub.cursorErrs, errDown)
		}
		begun := time.Now()
		old, job := state("a", true), state("job", true)
		old.Created = begun.Add(-time.Hour)
		rt := newRuntime(old)
		launch(t, hub, rt, nil)
		rt.none(t, "without cursors")
		time.Sleep(3 * time.Second)

		job.Created = begun.Add(3 * time.Second)
		rt.set(old, job)
		rt.events <- collect.Event{Action: "start", ID: "job"}
		s := rt.open(t, "job", true)
		if !s.opt.After.Latest().IsZero() || !s.opt.Since.IsZero() {
			t.Errorf("a new container is read with %+v, want from its beginning", s.opt)
		}
		s.lines <- line(7)
		// The other one's events do not start a reader either.
		rt.events <- collect.Event{Action: "die", ID: "a"}
		rt.events <- collect.Event{Action: "start", ID: "a"}
		rt.none(t, "without cursors")
		rt.set(old)
		rt.events <- collect.Event{Action: "die", ID: "job"}
		synctest.Wait() // the supervisor has it before the reader ends
		s.end <- nil
		rt.open(t, "job", false).end <- nil
		looks := rt.looks()
		time.Sleep(reconcileEvery)
		rt.none(t, "without cursors")
		if rt.looks() == looks {
			t.Fatal("no look since")
		}

		time.Sleep(time.Minute)
		if s := rt.open(t, "a", true); s.opt.After != known {
			t.Errorf("after %+v, want the hub's %+v", s.opt.After, known)
		}
		if got := hub.texts("job"); !slices.Equal(got, []string{"line 7"}) {
			t.Errorf("the new container's lines %q", got)
		}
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
		s = rt.open(t, "a", false) // the follower's end proves nothing
		if s.opt.After != want {
			t.Errorf("the last read is after %+v, want %+v", s.opt.After, want)
		}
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

// A stream that ended early, and a container that dies before the next reader: its last lines are read at once, with
// the event as well as without.
func TestSupervisor_diesAfterAnEarlyEnd(t *testing.T) {
	for _, event := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			rt := newRuntime(state("a", true), state("other", false))
			launch(t, &fakeHub{}, rt, nil)
			var s *session
			for _, o := range rt.opened() {
				if o.id == "a" {
					s = o
				} else {
					o.end <- nil
				}
			}
			s.lines <- line(1)
			s.end <- nil
			rt.none(t, "still running")
			rt.set(state("a", false), state("other", false))
			if event {
				rt.events <- collect.Event{Action: "die", ID: "a"}
			} else {
				rt.events <- collect.Event{Action: "start", ID: "unknown"} // any reason for a look
			}
			s = rt.open(t, "a", false)
			if s.opt.After.Stdout != line(1).Pos() {
				t.Errorf("event %t: read with %+v", event, s.opt)
			}
			s.end <- nil
			looks := rt.looks()
			time.Sleep(2 * reconcileEvery)
			rt.none(t, "read to its end")
			if rt.looks() == looks {
				t.Error("no look since")
			}
		})
	}
}

// What happens between a look and the runtime's taking the subscription is made up for, at the start and after a break;
// an event that was seen already does no harm.
func TestSupervisor_eventsBeforeTheSubscription(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rt := newRuntime(state("a", false))
		release := rt.hold()
		launch(t, &fakeHub{}, rt, nil)
		rt.open(t, "a", false).end <- nil
		rt.none(t, "read to its end")
		time.Sleep(time.Second)
		rt.unseen("a", "start", "die")
		rt.none(t, "before the subscription")
		release()
		rt.open(t, "a", false).end <- nil
		rt.none(t, "read to its end")

		release = rt.hold()
		rt.broken <- io.EOF
		time.Sleep(eventsRetryFirst)
		rt.open(t, "a", false).end <- nil // for what may have happened before the look
		rt.none(t, "read to its end")
		time.Sleep(time.Second)
		rt.unseen("a", "start", "die")
		release()
		rt.open(t, "a", false).end <- nil
		rt.events <- collect.Event{Action: "die", ID: "a"}
		rt.none(t, "a die that is dealt with")

		// Replayed to a reader that is on the current run already.
		rt.set(state("a", true))
		rt.events <- collect.Event{Action: "start", ID: "a"}
		s := rt.open(t, "a", true)
		rt.events <- collect.Event{Action: "die", ID: "a"}
		rt.events <- collect.Event{Action: "start", ID: "a"}
		rt.none(t, "one reader is enough")
		rt.set(state("a", false))
		rt.events <- collect.Event{Action: "die", ID: "a"}
		s.end <- nil
		rt.open(t, "a", false).end <- nil
		rt.none(t, "read to its end")
	})
}

// The log of a container that is being removed is gone: no retry, no error, no warning.
func TestSupervisor_containerGone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rt := newRuntime(state("a", true))
		book := &logbook{}
		p := launch(t, &fakeHub{}, rt, func(o *Options) {
			o.Log = slog.New(slog.NewTextHandler(book, &slog.HandlerOptions{Level: slog.LevelDebug}))
		})
		s := rt.open(t, "a", true)
		s.end <- errDown
		synctest.Wait()
		if errs, _ := p.Status(); errs["a"] == "" {
			t.Fatal("no error of an ordinary fault")
		}
		before := strings.Count(book.String(), "\n")
		rt.set(state("a", false)) // still listed
		rt.events <- collect.Event{Action: "die", ID: "a"}
		rt.open(t, "a", false).end <- fmt.Errorf("status 409: %w", collect.ErrGone)
		synctest.Wait()
		if errs, _ := p.Status(); len(errs) != 0 {
			t.Errorf("errors %q", errs)
		}
		looks := rt.looks()
		rt.events <- collect.Event{Action: "die", ID: "a"}
		time.Sleep(2 * reconcileEvery)
		rt.none(t, "gone")
		if rt.looks() == looks {
			t.Error("no look since")
		}
		added := strings.Split(strings.TrimSpace(book.String()), "\n")[before:]
		if len(added) != 1 || !strings.Contains(added[0], "level=DEBUG") {
			t.Errorf("logged %q, want one line at debug", added)
		}
	})
}

// A log driver that does not support reading never will: no further reader, no error, no warning, whatever happens to
// the container, also while its only reader is still busy.
func TestSupervisor_unreadable(t *testing.T) {
	for name, meanwhile := range map[string][]string{"running": nil, "died": {"die"}, "restarted": {"die", "start"}} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				hub := &fakeHub{}
				rt := newRuntime(state("a", true))
				book := &logbook{}
				p := launch(t, hub, rt, func(o *Options) {
					o.Log = slog.New(slog.NewTextHandler(book, &slog.HandlerOptions{Level: slog.LevelDebug}))
				})
				rt.open(t, "a", true).end <- errDown
				synctest.Wait()
				if errs, _ := p.Status(); errs["a"] == "" {
					t.Fatal("no error of an ordinary fault")
				}
				time.Sleep(readRetryFirst)
				s := rt.open(t, "a", true)
				rt.set(state("a", true), state("b", true))
				rt.events <- collect.Event{Action: "start", ID: "b"}
				other := rt.open(t, "b", true)
				for _, action := range meanwhile {
					rt.events <- collect.Event{Action: action, ID: "a"}
				}
				synctest.Wait() // the supervisor has them before the reader ends
				before := strings.Count(book.String(), "\n")
				s.end <- fmt.Errorf("status 501: %w", collect.ErrUnreadable)
				rt.none(t, "unreadable")
				if errs, _ := p.Status(); len(errs) != 0 {
					t.Errorf("errors %q", errs)
				}

				looked := func(when string, wait time.Duration) {
					t.Helper()
					looks := rt.looks()
					time.Sleep(wait)
					rt.none(t, when)
					if rt.looks() == looks {
						t.Errorf("%s: no look since", when)
					}
				}
				looked("running", 3*reconcileEvery)
				rt.set(state("a", false), state("b", true))
				rt.events <- collect.Event{Action: "die", ID: "a"}
				looked("stopped", 2*reconcileEvery)
				rt.set(state("a", true), state("b", true))
				rt.events <- collect.Event{Action: "start", ID: "a"}
				looked("started again", 2*reconcileEvery)
				if errs, _ := p.Status(); len(errs) != 0 {
					t.Errorf("errors %q", errs)
				}
				added := strings.Split(strings.TrimSpace(book.String()), "\n")[before:]
				if len(added) != 1 || !strings.Contains(added[0], "level=DEBUG") || !strings.Contains(added[0], "n-a") {
					t.Errorf("logged %q, want one line at debug", added)
				}

				rt.broken <- io.EOF // the look after a break reads again what stands still
				looked("events back", eventsRetryFirst)

				// The other one is read all the while.
				other.lines <- line(1)
				other.end <- nil
				if s := rt.open(t, "b", true); s.opt.After.Stdout != line(1).Pos() {
					t.Errorf("the other one is read on with %+v", s.opt)
				}
			})
		})
	}
}

// A clock set back shows in the hello until the timestamps are past the old mark, whatever else the reader does.
func TestSupervisor_clockBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rt := newRuntime(state("a", true))
		p := launch(t, &fakeHub{}, rt, nil)
		status := func() string {
			synctest.Wait()
			errs, _ := p.Status()
			return errs["a"]
		}
		const want = "timestamps went back by 6ns at 2026-01-01T00:00:00.000000009Z: lines may be dropped until the " +
			"clock catches up"
		s := rt.open(t, "a", true)
		s.lines <- line(9)
		if got := status(); got != "" {
			t.Fatalf("status %q before the step", got)
		}
		s.opt.ClockBack(agentwire.StreamStdout, line(9).TS, line(3).TS)
		s.lines <- line(3)
		s.lines <- line(9) // not past it
		if got := status(); got != want {
			t.Errorf("status %q, want %q", got, want)
		}

		// The next reader comes across the same step again; its own fault is told too.
		s.end <- errDown
		if got := status(); got != errDown.Error()+"; "+want {
			t.Errorf("status %q after a fault", got)
		}
		time.Sleep(readRetryFirst)
		s = rt.open(t, "a", true)
		s.opt.ClockBack(agentwire.StreamStdout, line(9).TS, line(3).TS)
		s.lines <- agentwire.Line{TS: line(12).TS, Stream: agentwire.StreamStderr} // the other stream says nothing
		if got := status(); got != want {
			t.Errorf("status %q of the next reader, want %q", got, want)
		}
		if n := strings.Count(p.log.String(), "timestamps went back"); n != 1 ||
			!strings.Contains(p.log.String(), "level=WARN msg=\"a container's timestamps went back") {
			t.Errorf("%d warnings, want one:\n%s", n, p.log)
		}
		s.lines <- line(10)
		if got := status(); got != "" {
			t.Errorf("status %q once the clock has caught up", got)
		}
	})
}

func TestSupervisor_readerFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rt := newRuntime(state("a", true), state("b", true))
		p := launch(t, &fakeHub{}, rt, nil)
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
			s.end <- errDown
			failed := time.Now()
			if status() != errDown.Error() {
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
		s.end <- errDown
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
