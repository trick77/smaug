// Package ship brings the containers' log lines to the hub: a supervisor per socket keeps a reader on every container,
// all readers fill one bounded buffer, one sender empties it: it posts one batch at a time and has the next one encoded
// meanwhile.
package ship

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math/rand/v2"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/trick77/ship/kit/logging"

	"github.com/trick77/smaug/internal/agent/client"
	"github.com/trick77/smaug/internal/agent/collect"
	"github.com/trick77/smaug/internal/agentwire"
)

// flushTimeout bounds the last flush at shutdown; Docker kills a container 10 s after the SIGTERM.
const flushTimeout = 5 * time.Second

// Hub is what the pipeline needs of a client.Client.
type Hub interface {
	// PostLogs takes what agentwire.EncodeBatch returns.
	PostLogs(ctx context.Context, body []byte) (agentwire.BatchResult, error)
	Cursors(ctx context.Context) (agentwire.Cursors, error)
}

// Runtime is what the pipeline needs of a collect.Runtime.
type Runtime interface {
	List(ctx context.Context) ([]collect.State, error)
	Logs(ctx context.Context, id string, opt collect.LogOptions, emit func(agentwire.Line) error) error
	Events(ctx context.Context, since time.Time, emit func(collect.Event)) error
}

// Options configure a Pipeline.
type Options struct {
	Hub      Hub
	Runtimes []Runtime
	Backfill time.Duration // how far before the start a container the hub does not know is read
	Buffer   int           // bytes held while the hub is away
	BatchAge time.Duration // how long a line waits for others; 0 = agentwire.BatchAge
	Log      *slog.Logger
	Journal  *JournalOptions // nil: the host's journal is not read
}

// Pipeline reads logs and sends them.
type Pipeline struct {
	opt    Options
	buf    *buffer
	status *status
}

// New builds a Pipeline; Run starts it.
func New(opt Options) *Pipeline {
	return &Pipeline{opt: opt, buf: newBuffer(opt.Buffer, opt.BatchAge),
		status: &status{errs: map[string]string{}, behind: map[stream]clockStep{}}}
}

// Status is for the hello: why a container's log cannot be read, by container id, and what else the host's owner
// should know. It never waits for the hub or a socket.
func (p *Pipeline) Status() (containerErrors map[string]string, notes []string) {
	return p.status.get()
}

// Journal reports whether the host's journal is being read: true from its first entry on, whatever its level.
func (p *Pipeline) Journal() bool { return p.status.reading.Load() }

// Run ships until ctx ends, then stops the readers and flushes what is buffered for at most flushTimeout. What does
// not arrive is read again after the next start: the hub's cursors are behind it. To be called once.
func (p *Pipeline) Run(ctx context.Context) {
	begun := time.Now()
	sendCtx, stopSending := context.WithCancel(context.WithoutCancel(ctx))
	defer stopSending()
	drain := make(chan struct{})
	var sending, reading sync.WaitGroup
	sending.Go(func() {
		s := &sender{hub: p.opt.Hub, buf: p.buf, status: p.status, log: p.opt.Log,
			outage: outage{log: p.opt.Log, broken: "sending logs failed, retrying", repaired: "sending logs works again"}}
		s.run(sendCtx, drain)
	})
	for _, rt := range p.opt.Runtimes {
		reading.Go(func() { newSupervisor(rt, p, begun).run(ctx) })
	}
	if p.opt.Journal != nil {
		reading.Go(func() { newJournalFollower(*p.opt.Journal, p, begun).run(ctx) })
	}
	<-ctx.Done()
	reading.Wait() // nothing may enter the buffer behind the sender's back
	defer time.AfterFunc(flushTimeout, stopSending).Stop()
	close(drain)
	sending.Wait()
	if n := p.buf.lines(); n > 0 {
		p.opt.Log.Info("stopping with unsent lines, the next start reads them again", "lines", n)
	}
}

// status is what the hello reports about the pipeline.
type status struct {
	steps   atomic.Int64 // len(behind), for reached: every line of every reader asks
	reading atomic.Bool  // the journal gave a first entry

	mu      sync.Mutex
	errs    map[string]string // by container id
	behind  map[stream]clockStep
	batches int // refused by the hub
	lines   int
	last    string

	journalErr  string // why the journal cannot be read
	journalSaid string // what the running journalctl complained of last
	journalNote string // the latest clock step in it
	journalOf   string // the source id journalNote is about
}

// stream is one stream of one container.
type stream struct{ id, name string }

// clockStep is a clock that was set back while a stream was read. The hub drops the stream's lines up to mark: its
// cursor is there, and their positions look stored.
type clockStep struct {
	mark time.Time // the highest timestamp before
	back time.Duration
}

func (c clockStep) String() string {
	return fmt.Sprintf("timestamps went back by %s at %s: lines may be dropped until the clock catches up", c.back,
		c.mark.Format(time.RFC3339Nano))
}

func (s *status) get() (map[string]string, []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	errs := maps.Clone(s.errs)
	for of := range s.behind {
		out, err := s.behind[stream{of.id, agentwire.StreamStdout}], s.behind[stream{of.id, agentwire.StreamStderr}]
		if of.name == agentwire.StreamStdout && err.mark.After(out.mark) ||
			of.name == agentwire.StreamStderr && !err.mark.After(out.mark) {
			continue // one step moves both streams: the later mark says it all
		}
		text := s.behind[of].String()
		if errs[of.id] != "" {
			text = errs[of.id] + "; " + text
		}
		errs[of.id] = text
	}
	var notes []string
	if s.batches > 0 {
		notes = append(notes, fmt.Sprintf("%d batches (%d lines) refused by the hub, last: %s", s.batches, s.lines, s.last))
	}
	if s.journalErr != "" {
		notes = append(notes, "journal: "+s.journalErr)
	}
	if s.journalSaid != "" {
		notes = append(notes, "journal: "+s.journalSaid)
	}
	if s.journalNote != "" {
		notes = append(notes, "journal: "+s.journalNote)
	}
	return errs, notes
}

// journalFailed records why the journal cannot be read.
func (s *status) journalFailed(reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.journalErr = reason
}

// journalReads says that an entry arrived.
func (s *status) journalReads() { s.reading.Store(true) }

// journalWorks drops why the journal could not be read.
func (s *status) journalWorks() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.journalErr = ""
}

// journalComplains records what journalctl said, "" for one that has just started.
func (s *status) journalComplains(line string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.journalSaid = line
}

// journalWentBack records a clock step in the journal, in place of an earlier one.
func (s *status) journalWentBack(id, note string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.journalOf, s.journalNote = id, note
}

// journalReached drops the clock step of a source that is past its mark, unless a later one took its place.
func (s *status) journalReached(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.journalOf == id {
		s.journalOf, s.journalNote = "", ""
	}
}

func (s *status) refused(lines int, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.batches++
	s.lines += lines
	s.last = reason
}

// fail records a container's error and reports whether it had none.
func (s *status) fail(id, reason string) (isNew bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, had := s.errs[id]
	s.errs[id] = reason
	return !had
}

// wentBack records a clock step and reports whether it is the container's first.
func (s *status) wentBack(of stream, step clockStep) (isNew bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, out := s.behind[stream{of.id, agentwire.StreamStdout}]
	_, err := s.behind[stream{of.id, agentwire.StreamStderr}]
	s.behind[of] = step
	s.steps.Store(int64(len(s.behind)))
	return !out && !err
}

// reached drops a stream's clock step once a line is past its mark. The stream's own reader records the step, so it
// cannot miss one without the lock.
func (s *status) reached(of stream, ts time.Time) {
	if s.steps.Load() == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if step, ok := s.behind[of]; ok && ts.After(step.mark) {
		delete(s.behind, of)
		s.steps.Store(int64(len(s.behind)))
	}
}

// forget drops everything about a container.
func (s *status) forget(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.errs, id)
	delete(s.behind, stream{id, agentwire.StreamStdout})
	delete(s.behind, stream{id, agentwire.StreamStderr})
	s.steps.Store(int64(len(s.behind)))
}

// clear drops a container's read error and reports whether it had one.
func (s *status) clear(id string) (had bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, had = s.errs[id]
	delete(s.errs, id)
	return had
}

// outage logs only when something starts and stops failing: the agent's own log is collected too, a line per attempt
// would feed the pipeline it complains about.
type outage struct {
	log              *slog.Logger
	broken, repaired string
	failing          bool
}

func (o *outage) fail(err error) {
	level := slog.LevelWarn
	if o.failing {
		level = slog.LevelDebug
	}
	o.failing = true
	o.log.Log(context.Background(), level, o.broken, logging.Err(err))
}

func (o *outage) end() {
	if o.failing {
		o.failing = false
		o.log.Info(o.repaired)
	}
}

// backoff doubles from first to limit.
type backoff struct{ first, limit, cur time.Duration }

func (b *backoff) next() time.Duration {
	b.cur = min(max(2*b.cur, b.first), b.limit)
	return b.cur
}

func (b *backoff) reset() { b.cur = 0 }

// The waits after a failed request to the hub.
const (
	hubRetryFirst = time.Second
	hubRetryMax   = time.Minute
	retryAfterMax = 5 * time.Minute
)

func newHubBackoff() backoff { return backoff{first: hubRetryFirst, limit: hubRetryMax} }

// after is the wait a failed request to the hub asks for, up to 10 % longer: agents a restarted hub has thrown out
// together should not come back together.
func (b *backoff) after(err error) time.Duration {
	var d time.Duration
	var se *client.StatusError
	if errors.As(err, &se) && se.Code == http.StatusServiceUnavailable && se.RetryAfter > 0 {
		d = min(se.RetryAfter, retryAfterMax)
	} else {
		d = b.next()
	}
	return d + time.Duration(rand.Float64()*0.1*float64(d)) //nolint:gosec // G404: spreads agents, not a secret
}
