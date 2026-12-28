package ship

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/trick77/ship/kit/run"

	"github.com/trick77/smaug/internal/agent/journal"
	"github.com/trick77/smaug/internal/agentwire"
)

const (
	// journalRetryFirst doubles up to journalRetryMax: the waits after journalctl ended.
	journalRetryFirst = 5 * time.Second
	journalRetryMax   = time.Minute
	// maxComplaints is how many different ones are logged and remembered.
	maxComplaints = 100
)

// resumeOverlap is how far before the highest position the journal is read again at most, see journalFollower.since.
const resumeOverlap = 24 * time.Hour

// JournalOptions say how the host's systemd journal is read.
type JournalOptions struct {
	Dir     string
	Command string // "" = journal.DefaultCommand
	// Follow is journal.Follow when nil. It calls Options.Entry and emit on the caller's goroutine.
	Follow func(ctx context.Context, opt journal.Options, emit func(journal.Source, agentwire.Line) error) error
}

// journalFollower keeps a journalctl running and pushes the lines the hub does not have. Its goroutine alone owns the
// state; the hello reads what status holds.
type journalFollower struct {
	opt    JournalOptions
	hub    Hub
	buf    *buffer
	status *status
	log    *slog.Logger
	begin  time.Time // where a journal without a position is read from
	now    func() time.Time

	sources map[string]*journalSource // by id, kept for good: the names are units and programs, few

	// Of the running journalctl: works says that it does, worked that it was called. Only works touches worked, outage
	// and wait then, once, from whichever goroutine.
	works  func()
	worked bool
	outage outage
	wait   backoff
	told   map[string]bool // the complaints logged, its goroutine's alone
}

// journalSource is how far one source is read.
type journalSource struct {
	source
	pos  agentwire.Cursor // in the buffer or stored
	high time.Time        // the highest timestamp this journalctl gave
	mark time.Time        // the position the clock is behind, told of, and no line is past it yet; else zero
}

func newJournalFollower(opt JournalOptions, p *Pipeline, begun time.Time) *journalFollower {
	if opt.Follow == nil {
		opt.Follow = journal.Follow
	}
	return &journalFollower{opt: opt, hub: p.opt.Hub, buf: p.buf, status: p.status, log: p.opt.Log,
		begin: begun.Add(-p.opt.Backfill), now: time.Now, worked: true, sources: map[string]*journalSource{},
		outage: outage{log: p.opt.Log, broken: "reading the journal failed, retrying",
			repaired: "reading the journal works again"},
		wait: backoff{first: journalRetryFirst, limit: journalRetryMax}}
}

// run ends with ctx.
func (f *journalFollower) run(ctx context.Context) {
	if !f.fetchCursors(ctx) {
		return
	}
	for {
		err := f.follow(ctx)
		if ctx.Err() != nil {
			return
		}
		f.status.journalFailed(err.Error())
		f.outage.fail(err)
		if !run.Sleep(ctx, f.wait.next()) {
			return
		}
	}
}

// follow runs one journalctl to its end. That it gives entries proves nothing: one that always dies at the same place
// reads the old ones each time. It works once it has lived for journalRetryMax or given a line the hub does not have.
func (f *journalFollower) follow(ctx context.Context) error {
	for _, s := range f.sources {
		s.high = time.Time{}
	}
	if f.worked { // else it is the same outage, with the same complaints
		f.told = map[string]bool{}
	}
	f.worked = false
	f.works = sync.OnceFunc(func() {
		f.worked = true
		f.status.journalWorks()
		f.outage.end()
		f.wait.reset()
	})
	f.status.journalComplains("")

	alive, ended := context.WithCancel(ctx)
	var watch sync.WaitGroup
	watch.Go(func() {
		if run.Sleep(alive, journalRetryMax) {
			f.works()
		}
	})
	err := f.opt.Follow(ctx, journal.Options{Command: f.opt.Command, Dir: f.opt.Dir, Since: f.since(),
		Entry: f.status.journalReads, Complaint: f.complaint},
		func(src journal.Source, l agentwire.Line) error { return f.line(ctx, src, l) })
	ended()
	watch.Wait()
	return err
}

// complaint takes a line journalctl wrote to stderr while it goes on: it may have left a file out. Each text is logged
// once, the agent's own log is collected too.
func (f *journalFollower) complaint(line string) {
	f.status.journalComplains(line)
	if f.told[line] || len(f.told) == maxComplaints {
		return
	}
	f.told[line] = true
	f.log.Warn("journalctl complains", "stderr", line)
}

// fetchCursors asks the hub until it answers; false when ctx ended. Nothing is read before: it would be everything
// since the backfill again.
func (f *journalFollower) fetchCursors(ctx context.Context) bool {
	o := outage{log: f.log, broken: "fetching the hub's journal cursors failed, retrying",
		repaired: "fetched the hub's journal cursors"}
	wait := newHubBackoff()
	for {
		cs, err := f.hub.Cursors(ctx)
		if ctx.Err() != nil {
			return false
		}
		if err == nil {
			o.end()
			for id, c := range cs.Containers {
				name, ok := strings.CutPrefix(id, agentwire.JournalIDPrefix)
				if pos := c.Of(agentwire.StreamJournal); ok && !pos.IsZero() {
					f.source(journal.Source{ID: id, Name: name}).pos = pos
				}
			}
			return true
		}
		o.fail(err)
		if !run.Sleep(ctx, wait.after(err)) {
			return false
		}
	}
}

// source is the state of src, new when there is none.
func (f *journalFollower) source(src journal.Source) *journalSource {
	s := f.sources[src.ID]
	if s == nil {
		s = &journalSource{source: source{id: src.ID, name: src.Name, runtime: agentwire.RuntimeJournal}}
		f.sources[src.ID] = s
	}
	return s
}

// since is where journalctl starts to read, a whole second: it takes no fraction.
//
// The positions are per source, but journalctl selects by time. After the clock went back a source's unsent lines may
// lie below another one's position, so the lowest position counts. Not without a bound: a source that was silent for
// weeks would make every start read weeks again.
//
// What that loses when the agent restarts before they are sent, after the clock went back: the lines of a step over
// resumeOverlap; and, however small the step, those of a source the hub has no cursor for yet, below the lowest position
// or now. Accepted.
//
// Never after now: a host that booted with its clock in 2040 leaves such a position, and from there journalctl shows
// nothing, in silence (measured, systemd 257).
func (f *journalFollower) since() time.Time {
	now := f.now()
	var low, high time.Time
	for _, s := range f.sources {
		if s.pos.IsZero() {
			continue
		}
		if low.IsZero() || s.pos.TS.Before(low) {
			low = s.pos.TS
		}
		if s.pos.TS.After(high) {
			high = s.pos.TS
		}
	}
	if low.IsZero() {
		return earlier(f.begin, now)
	}
	low, high = earlier(low, now), earlier(high, now)
	if bound := high.Add(-resumeOverlap); low.Before(bound) {
		low = bound
	}
	return low.Truncate(time.Second)
}

func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// line pushes l if it is above its source's position. It waits while the buffer is full, and journalctl with it.
func (f *journalFollower) line(ctx context.Context, src journal.Source, l agentwire.Line) error {
	s := f.source(src)
	f.watchClock(s, l.TS)
	if !s.pos.Less(l.Pos()) {
		f.watchFuture(s, l.TS)
		return nil
	}
	if err := f.buf.push(ctx, &s.source, l); err != nil {
		return err
	}
	s.pos = l.Pos()
	f.works()
	return nil
}

// watchFuture notes when a line is dropped for a position the clock has yet to reach: left by a clock that was ahead
// before this agent started, so watchClock sees no step. A line from the future itself is only read again.
func (f *journalFollower) watchFuture(s *journalSource, ts time.Time) {
	now := f.now()
	if !s.pos.TS.After(now) || ts.After(now) || s.mark.Equal(s.pos.TS) {
		return
	}
	s.mark = s.pos.TS
	note := "stored position lies in the future at " + s.mark.Format(time.RFC3339Nano) +
		": lines are dropped until the clock catches up"
	f.status.journalWentBack(s.id, s.name+": "+note)
	f.log.Warn("a journal source's "+note, "source", s.name)
}

// watchClock notes when a source's timestamps go back behind its position: the hub drops its lines until they are past
// it. Judged by what this journalctl gave: a restarted one reads lines below the position again, and that is no step,
// nor is an old one the position has left behind.
func (f *journalFollower) watchClock(s *journalSource, ts time.Time) {
	if !s.mark.IsZero() && ts.After(s.mark) {
		s.mark = time.Time{}
		f.status.journalReached(s.id)
	}
	if !ts.Before(s.high) {
		s.high = ts
		return
	}
	if s.high.Before(s.pos.TS) || s.mark.Equal(s.pos.TS) { // an old step, or told already
		return
	}
	s.mark = s.pos.TS
	step := clockStep{mark: s.mark, back: s.mark.Sub(ts)}
	f.status.journalWentBack(s.id, s.name+": "+step.String())
	f.log.Warn("a journal source's "+step.String(), "source", s.name)
}
