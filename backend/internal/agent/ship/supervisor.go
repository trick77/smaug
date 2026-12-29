package ship

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/trick77/ship/kit/logging"
	"github.com/trick77/ship/kit/run"

	"github.com/trick77/smaug/internal/agent/collect"
	"github.com/trick77/smaug/internal/agentwire"
)

const (
	// reconcileEvery is the time between two looks at all containers, the safety net under the events.
	reconcileEvery = 30 * time.Second
	// listRetry is the wait after a look that failed.
	listRetry = 5 * time.Second
	// readRetryFirst doubles up to readRetryMax: the waits after a reader failed.
	readRetryFirst = 5 * time.Second
	readRetryMax   = time.Minute
	// eventsRetryFirst doubles up to eventsRetryMax: the waits after the events stream broke.
	eventsRetryFirst = time.Second
	eventsRetryMax   = time.Minute
)

// supervisor keeps a reader on every container of one runtime. Its loop alone owns the containers' state and never
// waits for a reader or the hub; the readers are goroutines that report back through done.
type supervisor struct {
	rt     Runtime
	hub    Hub
	buf    *buffer
	status *status
	log    *slog.Logger
	begun  time.Time // the agent's start
	since  time.Time // where a container without a position is read from

	wg      sync.WaitGroup // readers, the events follower and the cursors' fetcher
	events  chan collect.Event
	resync  chan struct{} // the events stream is being opened again
	done    chan ended
	fetched chan map[string]agentwire.StreamCursors // the hub's cursors, once

	known      bool                               // the hub's cursors have arrived
	cursors    map[string]agentwire.StreamCursors // those of containers no look has seen yet; nil after the next one
	containers map[string]*container
	looked     time.Time // start of the last look
	next       time.Time // the next look at the latest
	listing    outage
}

// container is one container's state, kept until it is gone from the runtime's list.
type container struct {
	collect.State
	fresh   bool                    // created after the agent's start: the hub cannot have a cursor for it
	pos     agentwire.StreamCursors // how far it is read: in the buffer or stored
	handled bool                    // it stands still and was read to its end since: by a reader that did not follow
	gone    bool                    // the runtime refuses its log for good; still listed until the removal is through
	// unreadable: its log driver does not support reading. Holds across restarts, the driver is fixed at creation.
	unreadable bool

	reading   bool
	followed  bool      // the last reader followed: the end of the log may be missing
	started   time.Time // of the last reader
	restarted bool      // a start event while reading: the reader may end with the previous run
	died      bool      // a die event while reading

	backoff backoff
	retryAt time.Time // no reader before
}

// ended is a finished reader's report.
type ended struct {
	id     string
	follow bool
	pos    agentwire.StreamCursors
	read   bool // at least one new line
	err    error
}

// newSupervisor: the backfill counts from begun, the agent's start, for all containers. Counted back from the moment a
// container is first seen, a short backfill would skip what a new one wrote before the agent got to it.
func newSupervisor(rt Runtime, p *Pipeline, begun time.Time) *supervisor {
	return &supervisor{rt: rt, hub: p.opt.Hub, buf: p.buf, status: p.status, log: p.opt.Log,
		begun: begun, since: begun.Add(-p.opt.Backfill),
		events: make(chan collect.Event), resync: make(chan struct{}), done: make(chan ended),
		fetched: make(chan map[string]agentwire.StreamCursors), containers: map[string]*container{},
		listing: outage{log: p.opt.Log, broken: "listing containers failed, retrying",
			repaired: "listing containers works again"}}
}

// run ends with ctx, after all its goroutines.
func (s *supervisor) run(ctx context.Context) {
	defer s.wg.Wait()
	from := time.Now() // before the first look
	s.wg.Go(func() { s.followEvents(ctx, from) })
	s.wg.Go(func() { s.fetchCursors(ctx) })
	for {
		s.look(ctx)
		if !s.wait(ctx) {
			return
		}
	}
}

// fetchCursors asks the hub until it answers and hands the cursors to the loop. Until then only fresh containers are
// read: any other would send everything since the backfill again.
func (s *supervisor) fetchCursors(ctx context.Context) {
	o := outage{log: s.log, broken: "fetching the hub's log cursors failed, retrying",
		repaired: "fetched the hub's log cursors"}
	wait := newHubBackoff()
	for {
		cs, err := s.hub.Cursors(ctx)
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			o.end()
			select {
			case s.fetched <- cs.Containers:
			case <-ctx.Done():
			}
			return
		}
		o.fail(err)
		if !run.Sleep(ctx, wait.after(err)) {
			return
		}
	}
}

// followEvents hands the runtime's events to the loop and opens the stream again when it breaks. Each stream starts
// with the events since from, a time before the look that goes with it: what happens between that look and the
// runtime's taking the subscription would be seen by neither. An event that the look has covered too does no harm.
func (s *supervisor) followEvents(ctx context.Context, from time.Time) {
	o := outage{log: s.log, broken: "container events broke off, reconnecting"}
	wait := backoff{first: eventsRetryFirst, limit: eventsRetryMax}
	for {
		opened := time.Now()
		err := s.rt.Events(ctx, from, func(e collect.Event) {
			select {
			case s.events <- e:
			case <-ctx.Done():
			}
		})
		if ctx.Err() != nil {
			return
		}
		if time.Since(opened) >= eventsRetryMax { // it did work
			wait.reset()
			o.failing = false
		}
		o.fail(err)
		if !run.Sleep(ctx, wait.next()) {
			return
		}
		from = time.Now()
		select {
		case s.resync <- struct{}{}:
		case <-ctx.Done():
			return
		}
	}
}

// wait handles what happens until another look is needed; false when ctx ended.
func (s *supervisor) wait(ctx context.Context) bool {
	for need := false; !need; {
		timer := time.NewTimer(time.Until(s.wakeAt()))
		select {
		case <-ctx.Done():
		case <-timer.C:
			need = true
		case e := <-s.events:
			need = s.event(ctx, e)
		case <-s.resync:
			// A container may have run and stopped again unseen.
			for _, c := range s.containers {
				c.handled = false
			}
			need = true
		case s.cursors = <-s.fetched:
			s.known, need = true, true
			for id, c := range s.containers {
				if !c.fresh {
					c.pos = s.cursors[id]
				}
			}
		case r := <-s.done:
			need = s.ended(ctx, r)
		}
		timer.Stop()
		if ctx.Err() != nil {
			return false
		}
	}
	// One look serves everything that waits already: a whole stack going down must not cost a look per container.
	for {
		select {
		case e := <-s.events:
			s.event(ctx, e)
		case r := <-s.done:
			s.ended(ctx, r)
		default:
			return true
		}
	}
}

// wakeAt is the next look, earlier when a failed reader is due before. One that was due at the last look already is
// not counted: that look dealt with it, or failed and set next.
func (s *supervisor) wakeAt() time.Time {
	at := s.next
	for _, c := range s.containers {
		if !c.reading && c.retryAt.After(s.looked) && c.retryAt.Before(at) {
			at = c.retryAt
		}
	}
	return at
}

// look lists the containers, starts the readers that are missing and forgets the containers that are gone.
func (s *supervisor) look(ctx context.Context) {
	s.looked = time.Now()
	list, err := s.rt.List(ctx)
	if err != nil {
		if ctx.Err() == nil {
			s.listing.fail(err)
		}
		s.next = time.Now().Add(listRetry)
		return
	}
	s.listing.end()
	s.next = time.Now().Add(reconcileEvery)
	seen := make(map[string]bool, len(list))
	for _, st := range list {
		if st.ID == "" || len(st.ID) > agentwire.MaxField {
			continue // no id the hub would take
		}
		seen[st.ID] = true
		c := s.containers[st.ID]
		if c == nil {
			c = &container{fresh: st.Created.After(s.begun), pos: s.cursors[st.ID],
				backoff: backoff{first: readRetryFirst, limit: readRetryMax}}
			s.containers[st.ID] = c
		}
		c.State = st
		s.check(ctx, c)
	}
	s.cursors = nil
	for id, c := range s.containers {
		if !seen[id] && !c.reading { // a reader may still be busy with the rest of a removed container
			delete(s.containers, id)
			s.status.forget(id)
		}
	}
}

// waits reports whether c's position is not known yet.
func (s *supervisor) waits(c *container) bool { return !s.known && !c.fresh }

// check starts the reader a listed container lacks.
func (s *supervisor) check(ctx context.Context, c *container) {
	switch {
	case c.Excluded, c.gone, c.unreadable, s.waits(c):
	case c.reading:
		// A followed log shows no sign of life before its first line, so staying connected counts as reading again.
		if s.looked.Sub(c.started) >= reconcileEvery {
			s.readsAgain(c.ID, c.Name)
		}
	case !c.Running && c.handled:
		c.retryAt = time.Time{}
	case c.retryAt.After(s.looked) && (c.Running || !c.followed): // the end of a log cannot wait, it may be removed
	default:
		s.start(ctx, c, c.Running)
	}
}

// event takes a container event and reports whether a look is needed. Destroy needs nothing: there is no log any
// more, and the next look forgets the container.
func (s *supervisor) event(ctx context.Context, e collect.Event) bool {
	c := s.containers[e.ID]
	switch {
	case e.Action != "start" && e.Action != "die":
		return false
	case c == nil:
		return true // only the list knows its name and labels
	case c.Excluded, c.gone, c.unreadable, s.waits(c):
		return false
	case e.Action == "start":
		if c.reading {
			c.restarted, c.died = true, false
			return false
		}
		c.handled, c.retryAt = false, time.Time{}
		return true
	case c.reading:
		c.died = true
	case !c.handled:
		s.start(ctx, c, false) // at once, a look may take longer than the container has left
	}
	return false
}

// start begins to read c where it was left.
func (s *supervisor) start(ctx context.Context, c *container, follow bool) {
	c.reading, c.followed, c.started = true, follow, time.Now()
	c.handled, c.restarted, c.died, c.retryAt = false, false, false, time.Time{}
	src := &source{id: c.ID, name: cut(c.Name), image: cut(c.Image), runtime: c.Runtime}
	opt := collect.LogOptions{After: c.pos, Follow: follow, ClockBack: func(name string, mark, ts time.Time) {
		step := clockStep{mark: mark, back: mark.Sub(ts)}
		if s.status.wentBack(stream{src.id, name}, step) {
			s.log.Warn("a container's "+step.String(), "container", src.name)
		}
	}}
	if c.pos.Latest().IsZero() && !c.fresh { // a fresh one from its beginning
		opt.Since = s.since
	}
	r := ended{id: c.ID, follow: follow, pos: c.pos}
	s.wg.Go(func() {
		r.err = s.rt.Logs(ctx, src.id, opt, func(l agentwire.Line) error {
			if err := s.buf.push(ctx, src, l); err != nil {
				return err
			}
			r.pos.Set(l.Stream, l.Pos())
			s.status.reached(stream{src.id, l.Stream}, l.TS)
			if !r.read {
				r.read = true
				s.readsAgain(src.id, src.name)
			}
			return nil
		})
		select {
		case s.done <- r:
		case <-ctx.Done():
		}
	})
}

// ended takes a reader's report and reports whether a look is needed.
func (s *supervisor) ended(ctx context.Context, r ended) bool {
	c := s.containers[r.id] // there: a container that is being read is not forgotten
	c.reading, c.pos = false, r.pos
	now := time.Now()
	lived := now.Sub(c.started)
	if errors.Is(r.err, collect.ErrGone) {
		c.gone = true
		s.status.forget(c.ID)
		s.log.DebugContext(ctx, "a container is gone, its log with it", "container", c.Name, logging.Err(r.err))
		return true // forgets it
	}
	if errors.Is(r.err, collect.ErrUnreadable) {
		c.unreadable = true
		s.status.forget(c.ID)
		s.log.DebugContext(ctx, "a container's log cannot be read, leaving it", "container", c.Name, logging.Err(r.err))
		return false // whatever happened to it meanwhile
	}
	if r.err == nil {
		s.readsAgain(c.ID, c.Name)
		// The end of a followed stream does not tell that the container stopped, or that its last lines were in it.
		c.handled = !r.follow && !c.restarted
		if r.follow && !c.restarted && lived < readRetryFirst {
			// Should it still run, the runtime ends the stream at once each time: no tight loop.
			c.retryAt = now.Add(c.backoff.next())
		} else {
			c.backoff.reset()
		}
		if r.follow && !c.restarted && c.died {
			s.start(ctx, c, false)
			return false
		}
		return r.follow || c.restarted
	}
	if r.read || lived >= readRetryMax {
		c.backoff.reset()
	}
	c.retryAt = now.Add(c.backoff.next())
	level := slog.LevelDebug
	if s.status.fail(c.ID, r.err.Error()) {
		level = slog.LevelWarn
	}
	s.log.Log(ctx, level, "reading a container's log failed, retrying", "container", c.Name, logging.Err(r.err))
	switch {
	case c.restarted:
		c.retryAt = time.Time{}
		return true
	case c.died:
		s.start(ctx, c, false) // what the failed reader has missed, before the container is removed
	}
	return false
}

// readsAgain clears a container's error.
func (s *supervisor) readsAgain(id, name string) {
	if s.status.clear(id) {
		s.log.Info("reading a container's log works again", "container", name)
	}
}

// cut shortens s to the hub's field limit: it would refuse the whole batch, the other containers' lines included.
func cut(s string) string {
	if len(s) <= agentwire.MaxField {
		return s
	}
	return strings.ToValidUTF8(s[:agentwire.MaxField], "")
}
