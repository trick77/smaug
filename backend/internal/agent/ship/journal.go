package ship

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/trick77/ship/kit/run"

	"github.com/trick77/smaug/internal/agent/journal"
	"github.com/trick77/smaug/internal/agentwire"
)

const (
	// journalRetryFirst doubles up to journalRetryMax: the waits after journalctl ended.
	journalRetryFirst = 5 * time.Second
	journalRetryMax   = time.Minute
)

// resumeOverlap is how far before the highest position the journal is read again at most, see journalFollower.since.
const resumeOverlap = 24 * time.Hour

// JournalOptions say how the host's systemd journal is read.
type JournalOptions struct {
	Dir     string
	Command string // "" = journal.DefaultCommand
	// Follow is journal.Follow when nil. It calls Options.Entry and emit on its own goroutine.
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

	sources map[string]*journalSource // by id, kept for good: the names are units and programs, few
	read    bool                      // this journalctl gave an entry
	outage  outage
	wait    backoff
}

// journalSource is how far one source is read.
type journalSource struct {
	source
	pos  agentwire.Cursor // in the buffer or stored
	high time.Time        // the highest timestamp this journalctl gave
	mark time.Time        // the clock went back behind it, and no line is past it yet; else zero
}

func newJournalFollower(opt JournalOptions, p *Pipeline, begun time.Time) *journalFollower {
	if opt.Follow == nil {
		opt.Follow = journal.Follow
	}
	return &journalFollower{opt: opt, hub: p.opt.Hub, buf: p.buf, status: p.status, log: p.opt.Log,
		begin: begun.Add(-p.opt.Backfill), sources: map[string]*journalSource{},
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
		f.read = false
		for _, s := range f.sources {
			s.high = time.Time{}
		}
		err := f.opt.Follow(ctx, journal.Options{Command: f.opt.Command, Dir: f.opt.Dir, Since: f.since(),
			Entry: f.entry}, func(src journal.Source, l agentwire.Line) error { return f.line(ctx, src, l) })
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
// weeks would make every start read weeks again. What that loses: the lines of a clock that went back by more than
// resumeOverlap, if the agent restarts before they are sent.
func (f *journalFollower) since() time.Time {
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
		return f.begin
	}
	if bound := high.Add(-resumeOverlap); low.Before(bound) {
		low = bound
	}
	return low.Truncate(time.Second)
}

// entry is told of every entry, line only of those that are shipped.
func (f *journalFollower) entry() {
	if f.read {
		return
	}
	f.read = true
	f.status.journalReads()
	f.outage.end()
	f.wait.reset()
}

// line pushes l if it is above its source's position. It waits while the buffer is full, and journalctl with it.
func (f *journalFollower) line(ctx context.Context, src journal.Source, l agentwire.Line) error {
	s := f.source(src)
	f.watchClock(s, l.TS)
	if !s.pos.Less(l.Pos()) {
		return nil
	}
	if err := f.buf.push(ctx, &s.source, l); err != nil {
		return err
	}
	s.pos = l.Pos()
	return nil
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
