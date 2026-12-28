package ship

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/trick77/smaug/internal/agent/journal"
	"github.com/trick77/smaug/internal/agentwire"
)

// The tests' clock starts at 2000-01-01 00:00 UTC, the bubble's; entries lie around it.

// wrote is the seq-th entry of the journal, by a source at a time after the bubble's start.
func wrote(source string, after time.Duration, seq int) written {
	return written{source, agentwire.Line{TS: time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC).Add(after), N: seq * 8,
		Stream: agentwire.StreamJournal, Text: fmt.Sprintf("entry %d", seq), Level: "warn"}}
}

// quiet is an entry below warn.
func quiet(after time.Duration, seq int) written {
	w := wrote("", after, seq)
	w.line.Text = ""
	return w
}

func entries(seqs ...int) (texts []string) {
	for _, n := range seqs {
		texts = append(texts, fmt.Sprintf("entry %d", n))
	}
	return texts
}

// expect waits for a batch and compares what the hub has stored of a source.
func (h *fakeHub) expect(t *testing.T, when, source string, seqs ...int) {
	t.Helper()
	time.Sleep(agentwire.BatchAge)
	synctest.Wait()
	if got, _ := h.messages(source); !slices.Equal(got, entries(seqs...)) {
		t.Errorf("%s: of %s the hub has %q, want %q", when, source, got, entries(seqs...))
	}
}

func notes(p pipeline) []string {
	_, out := p.Status()
	return out
}

func TestJournal_onceAcrossRestarts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const s, ms = time.Second, time.Millisecond
		begun := time.Now()
		hub, rt := &fakeHub{stores: true}, newRuntime()
		// Three entries at one time, two of them of the same source.
		j := newJournal(wrote("a", -48*time.Hour, 1), wrote("a", -20*s, 2), wrote("a", -10*s+700*ms, 3),
			wrote("a", -10*s+700*ms, 4), wrote("b", -10*s+700*ms, 5))
		p := launch(t, hub, rt, j.options)
		hub.expect(t, "first read", "a", 2, 3, 4)
		hub.expect(t, "first read", "b", 5)

		j.append(wrote("a", -10*s+700*ms, 6), wrote("b", 1*s, 7)) // while journalctl is away
		j.end <- errDown
		time.Sleep(journalRetryFirst)
		hub.expect(t, "journalctl restarted", "a", 2, 3, 4, 6)
		hub.expect(t, "journalctl restarted", "b", 5, 7)
		p.stop()

		j.append(wrote("c", 2*s, 8), wrote("a", 3*s, 9))
		p = launch(t, hub, rt, j.options)
		hub.expect(t, "agent restarted", "a", 2, 3, 4, 6, 9)
		hub.expect(t, "agent restarted", "b", 5, 7)
		hub.expect(t, "agent restarted", "c", 8)

		// The clock goes back: b's entries come to lie below a's position.
		j.add <- wrote("a", 1000*s, 10)
		j.add <- wrote("b", 500*s+300*ms, 11)
		hub.expect(t, "clock back", "b", 5, 7, 11)
		p.stop()
		j.append(wrote("b", 501*s, 12), wrote("a", 502*s, 13), wrote("b", 1001*s, 14))
		p = launch(t, hub, rt, j.options)
		hub.expect(t, "restarted after the clock went back", "b", 5, 7, 11, 12, 14)
		hub.expect(t, "restarted after the clock went back", "a", 2, 3, 4, 6, 9, 10) // 13 is below what the hub has
		p.stop()

		since, _ := j.opened()
		for i, want := range []time.Duration{-24 * time.Hour, -10 * s, -10 * s, 2 * s} {
			if i >= len(since) || !since[i].Equal(begun.Add(want)) {
				t.Errorf("read %d from %v, want %s after the start", i, since, want)
			}
		}
		if len(since) != 4 {
			t.Errorf("%d reads, want 4", len(since))
		}
		if _, n := hub.messages(""); n != 0 {
			t.Errorf("%d lines sent once more", n)
		}
	})
}

func TestJournal_since(t *testing.T) {
	start := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	cursor := func(at time.Duration) agentwire.StreamCursors {
		return agentwire.StreamCursors{Stdout: agentwire.Cursor{TS: start.Add(at), N: 8}}
	}
	type stored = map[string]agentwire.StreamCursors
	const day = 24 * time.Hour
	for name, tc := range map[string]struct {
		cursors stored
		want    time.Duration // after start; the backfill is an hour
	}{
		"none":              {nil, -time.Hour},
		"a container's":     {stored{"c1": cursor(-time.Minute)}, -time.Hour},
		"no position":       {stored{"journal:a": {}}, -time.Hour},
		"one":               {stored{"journal:a": cursor(-3 * day)}, -3 * day},
		"the lowest":        {stored{"journal:a": cursor(0), "journal:b": cursor(-90 * time.Minute)}, -90 * time.Minute},
		"a source at rest":  {stored{"journal:a": cursor(0), "journal:b": cursor(-40 * day)}, -day},
		"within a second":   {stored{"journal:a": cursor(-time.Millisecond)}, -time.Second},
		"bound in a second": {stored{"journal:a": cursor(time.Millisecond), "journal:b": cursor(-40 * day)}, -day},
		"in the future":     {stored{"journal:a": cursor(5000 * day)}, day},
		"all in the future": {stored{"journal:a": cursor(5000 * day), "journal:b": cursor(4000 * day)}, day},
		"one in the future": {stored{"journal:a": cursor(5000 * day), "journal:b": cursor(time.Hour)}, time.Hour},
		"bound below now":   {stored{"journal:a": cursor(5000 * day), "journal:b": cursor(-40 * day)}, 0},
	} {
		p := New(Options{Hub: &fakeHub{cursors: agentwire.Cursors{Containers: tc.cursors}}, Backfill: time.Hour})
		f := newJournalFollower(JournalOptions{}, p, start)
		f.now = func() time.Time { return start.Add(day) }
		if !f.fetchCursors(t.Context()) {
			t.Fatalf("%s: no cursors", name)
		}
		if got := f.since(); !got.Equal(start.Add(tc.want)) {
			t.Errorf("%s: since %s, want %s", name, got, start.Add(tc.want))
		}
	}
	// The agent started while the clock was ahead.
	f := newJournalFollower(JournalOptions{}, New(Options{Backfill: time.Hour}), start.Add(5000*day))
	f.now = func() time.Time { return start }
	if got := f.since(); !got.Equal(start) {
		t.Errorf("a start in the future: since %s, want %s", got, start)
	}
}

func TestJournal_waitsForTheCursors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		first := wrote("a", -10*time.Second, 1)
		hub := &fakeHub{stores: true, cursors: agentwire.Cursors{Containers: map[string]agentwire.StreamCursors{
			"journal:a": {Stdout: first.line.Pos()}}}}
		for range 10 { // the supervisor asks too; over 10 s for either
			hub.cursorErrs = append(hub.cursorErrs, errDown)
		}
		j := newJournal(first, wrote("a", -9*time.Second, 2))
		p := launch(t, hub, newRuntime(), j.options)
		time.Sleep(10 * time.Second)
		if since, _ := j.opened(); len(since) != 0 || p.Journal() {
			t.Fatalf("read from %v without the cursors", since)
		}
		time.Sleep(10 * time.Minute)
		hub.expect(t, "with the cursors", "a", 2)
		if since, _ := j.opened(); len(since) != 1 || !since[0].Equal(first.line.TS) {
			t.Errorf("read from %v, want once from %s", since, first.line.TS)
		}
	})
}

func TestJournal_fails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hub, j := &fakeHub{stores: true}, newJournal()
		p := launch(t, hub, newRuntime(), j.options)
		denied := errors.New("journalctl ended: exit status 1: insufficient permissions")
		// None but the entry resets the wait.
		waits := []time.Duration{5e9, 10e9, 20e9, 40e9, 60e9, 60e9}
		for i, want := range waits {
			_, at := j.opened()
			if len(at) != i+1 {
				t.Fatalf("%d reads, want %d", len(at), i+1)
			}
			j.end <- denied
			synctest.Wait()
			if got := notes(p); !slices.Equal(got, []string{"journal: " + denied.Error()}) {
				t.Fatalf("notes %q", got)
			}
			time.Sleep(want)
			if _, now := j.opened(); len(now) != i+2 || now[i+1].Sub(at[i]) != want {
				t.Fatalf("read at %v, want one more after %s", now, want)
			}
		}
		if p.Journal() {
			t.Error("Journal() without an entry")
		}
		j.add <- quiet(0, 1)
		synctest.Wait()
		if got := notes(p); len(got) != 1 || !p.Journal() {
			t.Errorf("after an entry: notes %q, Journal() = %t", got, p.Journal())
		}
		time.Sleep(journalRetryMax)
		synctest.Wait()
		if got := notes(p); got != nil {
			t.Errorf("%s later: notes %q", journalRetryMax, got)
		}
		_, before := j.opened()
		j.end <- denied
		time.Sleep(journalRetryFirst)
		if _, now := j.opened(); len(now) != len(before)+1 {
			t.Errorf("%d reads, want one more after %s", len(now), journalRetryFirst)
		}
		if !p.Journal() {
			t.Error("Journal() went back to false")
		}
		// One line per outage and recovery, whatever the number of attempts; the second one is not over yet.
		if log := p.log.String(); strings.Count(log, "level=WARN") != 2 || strings.Count(log, "level=INFO") != 1 ||
			strings.Count(log, "works again") != 1 || strings.Count(log, "\n") != 3 {
			t.Errorf("log:\n%s", log)
		}
	})
}

// A journalctl that dies at the same place reads the old entries each time before it does.
func TestJournal_diesAtTheSamePlace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		old := wrote("a", -10*time.Second, 1)
		hub := &fakeHub{stores: true, cursors: agentwire.Cursors{Containers: map[string]agentwire.StreamCursors{
			"journal:a": {Stdout: old.line.Pos()}}}}
		var mu sync.Mutex
		var at []time.Time
		waits := []time.Duration{5e9, 10e9, 20e9, 40e9, 60e9, 60e9, 5e9}
		p := launch(t, hub, newRuntime(), func(o *Options) {
			o.Journal = &JournalOptions{Follow: func(_ context.Context, opt journal.Options,
				emit func(journal.Source, agentwire.Line) error) error {
				mu.Lock()
				at = append(at, time.Now())
				n := len(at)
				mu.Unlock()
				opt.Complaint("the same words")
				read := []written{old}
				if n == len(waits) { // at last it gets further
					read = append(read, wrote("a", 0, 2))
				}
				for _, w := range read {
					opt.Entry()
					if err := emit(journal.Source{ID: "journal:a", Name: "a"}, w.line); err != nil {
						return err
					}
				}
				return errDown
			}}
		})
		want := []string{"journal: " + errDown.Error(), "journal: the same words"}
		for i, wait := range waits {
			synctest.Wait()
			if got := notes(p); !slices.Equal(got, want) || !p.Journal() {
				t.Errorf("after attempt %d: notes %q, Journal() = %t, want %q", i+1, got, p.Journal(), want)
			}
			log, warnings, recoveries := p.log.String(), 2, 0
			if i == len(waits)-1 { // the outage ended and a new one began
				warnings, recoveries = 3, 1
			}
			if strings.Count(log, "level=WARN") != warnings || strings.Count(log, "level=INFO") != recoveries {
				t.Errorf("after attempt %d: log:\n%s", i+1, log)
			}
			time.Sleep(wait)
			synctest.Wait()
			mu.Lock()
			if len(at) != i+2 || at[i+1].Sub(at[i]) != wait {
				t.Errorf("read at %v, want one more after %s", at, wait)
			}
			mu.Unlock()
		}
	})
}

func TestJournal_complains(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		j := newJournal()
		p := launch(t, &fakeHub{stores: true}, newRuntime(), j.options)
		expect := func(when string, warnings int, want ...string) {
			t.Helper()
			synctest.Wait()
			if got := notes(p); !slices.Equal(got, want) {
				t.Errorf("%s: notes %q, want %q", when, got, want)
			}
			if n := strings.Count(p.log.String(), "journalctl complains"); n != warnings {
				t.Errorf("%s: %d warnings, want %d:\n%s", when, n, warnings, p.log)
			}
		}
		j.say <- "a is truncated, ignoring file"
		expect("one", 1, "journal: a is truncated, ignoring file")
		j.say <- "b is truncated, ignoring file"
		j.say <- "a is truncated, ignoring file"
		j.say <- "b is truncated, ignoring file"
		time.Sleep(journalRetryMax)
		expect("the latest, each logged once", 2, "journal: b is truncated, ignoring file")
		j.end <- errDown
		time.Sleep(journalRetryFirst + journalRetryMax)
		expect("the next journalctl", 2)
		j.say <- "b is truncated, ignoring file"
		expect("the same from the next one", 3, "journal: b is truncated, ignoring file")
		for i := range 2 * maxComplaints {
			j.say <- fmt.Sprintf("complaint %d", i)
		}
		expect("ever new ones", 2+maxComplaints, fmt.Sprintf("journal: complaint %d", 2*maxComplaints-1))
	})
}

func TestJournal_readsAndLogsNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hub, j := &fakeHub{stores: true}, newJournal()
		p := launch(t, hub, newRuntime(), j.options)
		j.opened()
		if p.Journal() {
			t.Error("Journal() before the first entry")
		}
		j.add <- quiet(0, 1)
		synctest.Wait()
		if !p.Journal() {
			t.Error("Journal() is false after an entry below warn")
		}
		j.add <- wrote("a", 1, 2)
		hub.expect(t, "an entry", "a", 2)
		want := agentwire.ContainerLines{ID: "journal:a", Name: "a", Runtime: agentwire.RuntimeJournal,
			Lines: []agentwire.Line{wrote("a", 1, 2).line}}
		if posts, _ := hub.sent(); len(posts) != 1 || len(posts[0].Containers) != 1 ||
			fmt.Sprint(posts[0].Containers[0]) != fmt.Sprint(want) {
			t.Errorf("sent %+v, want %+v", posts, want)
		}
		start := time.Now()
		p.stop() // a goroutine left over would fail the bubble
		if d := time.Since(start); d != 0 || p.log.String() != "" {
			t.Errorf("stopped after %s, log:\n%s", d, p.log)
		}
	})
}

func TestJournal_bufferFull(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const count, limit = 3000, 300 << 10
		hub, j := &fakeHub{stores: true, answer: down}, newJournal()
		var seqs []int
		for i := range count {
			j.append(wrote("a", time.Duration(i/3)*time.Millisecond, i)) // three at a time
			seqs = append(seqs, i)
		}
		p := launch(t, hub, newRuntime(), func(o *Options) { j.options(o); o.Buffer = limit })
		time.Sleep(5 * time.Minute)
		synctest.Wait()
		if n := p.buf.lines(); n == 0 || n >= count {
			t.Fatalf("%d of %d lines buffered, want a full buffer", n, count)
		}
		hub.setAnswer(nil)
		time.Sleep(5 * time.Minute)
		hub.expect(t, "the hub is back", "a", seqs...)
		if since, _ := j.opened(); len(since) != 1 {
			t.Errorf("%d reads, want one that waited", len(since))
		}
	})
}

func TestJournal_stopsWithAFullBuffer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hub, j := &fakeHub{stores: true, answer: down}, newJournal()
		for i := range 3000 {
			j.append(wrote("a", time.Duration(i), i))
		}
		p := launch(t, hub, newRuntime(), func(o *Options) { j.options(o); o.Buffer = 100 << 10 })
		synctest.Wait()
		p.stop() // returns, or the bubble is deadlocked
		if notes(p) != nil || strings.Contains(p.log.String(), "journal") {
			t.Errorf("the stop counts as a fault: %q\n%s", notes(p), p.log)
		}
	})
}

func TestJournal_clockWentBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const m = time.Minute
		hub, j := &fakeHub{stores: true}, newJournal()
		p := launch(t, hub, newRuntime(), j.options)
		add := func(entries ...written) {
			for _, w := range entries {
				j.add <- w
			}
			synctest.Wait()
		}
		expect := func(when, note string, warnings int) {
			t.Helper()
			var want []string
			if note != "" {
				want = []string{"journal: " + note + ": lines may be dropped until the clock catches up"}
			}
			if got := notes(p); !slices.Equal(got, want) {
				t.Errorf("%s: notes %q, want %q", when, got, want)
			}
			if n := strings.Count(p.log.String(), "went back"); n != warnings {
				t.Errorf("%s: %d warnings, want %d:\n%s", when, n, warnings, p.log)
			}
		}
		const a, b = "a: timestamps went back by 10m0s at 2000-01-01T00:20:00Z",
			"b: timestamps went back by 11m0s at 2000-01-01T00:22:00Z"
		add(wrote("a", 20*m, 1), wrote("b", 15*m, 2))
		expect("each source has its own time", "", 0)
		add(wrote("b", 22*m, 3), wrote("a", 10*m, 4))
		expect("a went back", a, 1)
		add(wrote("a", 10*m+1, 5), wrote("a", 9*m, 6))
		expect("a is told of once", a, 1)
		add(wrote("b", 11*m, 7), wrote("a", 12*m, 8))
		expect("the latest one", b, 2)

		// Read again from the lowest position on: no news.
		j.end <- errDown
		synctest.Wait()
		time.Sleep(journalRetryFirst + journalRetryMax) // the fault is a note until then
		synctest.Wait()
		expect("journalctl restarted", b, 2)

		add(wrote("a", 21*m, 9))
		expect("a is past its mark, b is not", b, 2)
		add(wrote("b", 22*m, 10))
		expect("b is at its mark", b, 2)
		add(wrote("b", 22*m+1, 11))
		expect("b is past it", "", 2)
		hub.expect(t, "at last", "a", 1, 9)
		hub.expect(t, "at last", "b", 2, 3, 10, 11)

		// The old steps are read again and are none any more.
		j.end <- errDown
		synctest.Wait()
		time.Sleep(journalRetryFirst + journalRetryMax)
		synctest.Wait()
		expect("restarted after the steps", "", 2)
		p.stop()
		p = launch(t, hub, newRuntime(), j.options)
		synctest.Wait()
		expect("agent restarted", "", 0)
		add(wrote("a", 13*m, 12))
		expect("a new step", "a: timestamps went back by 8m0s at 2000-01-01T00:21:00Z", 1)
	})
}

// A clock that was ahead before the agent started: no step to see, but the hub drops everything until then.
func TestJournal_positionInTheFuture(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ahead := wrote("kernel", 1000*time.Hour, 1)
		hub := &fakeHub{stores: true, cursors: agentwire.Cursors{Containers: map[string]agentwire.StreamCursors{
			"journal:kernel": {Stdout: ahead.line.Pos()}}}}
		j := newJournal()
		p := launch(t, hub, newRuntime(), j.options)
		const note = "stored position lies in the future at 2000-02-11T16:00:00Z: lines are dropped until the clock catches up"
		expect := func(when string, want ...string) {
			t.Helper()
			synctest.Wait()
			if got := notes(p); !slices.Equal(got, want) {
				t.Errorf("%s: notes %q, want %q", when, got, want)
			}
			if n := strings.Count(p.log.String(), "a journal source's "+note); n != 1 {
				t.Errorf("%s: %d warnings, want 1:\n%s", when, n, p.log)
			}
		}
		j.add <- wrote("kernel", 0, 2)
		expect("an entry dated now", "journal: kernel: "+note)
		j.add <- wrote("kernel", 0, 3)
		expect("another one", "journal: kernel: "+note)
		j.end <- errDown
		synctest.Wait()
		time.Sleep(journalRetryFirst + journalRetryMax) // the fault is a note until then
		expect("journalctl restarted", "journal: kernel: "+note)
		if n := p.buf.lines(); n != 0 {
			t.Errorf("%d lines pushed", n)
		}
		hub.expect(t, "below the position", "kernel")

		j.add <- wrote("kernel", 1000*time.Hour+1, 4)
		expect("past the position")
		hub.expect(t, "past the position", "kernel", 4)
	})
}
