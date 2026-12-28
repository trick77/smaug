package ship

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/trick77/smaug/internal/agent/collect"
	"github.com/trick77/smaug/internal/agent/journal"
	"github.com/trick77/smaug/internal/agentwire"
	"github.com/trick77/smaug/internal/ingest"
	"github.com/trick77/smaug/internal/logdb"
)

// The tests run in a synctest bubble: its clock moves only when every goroutine waits, synctest.Wait returns when all
// have done what they can, and a goroutine left over at the end fails the test.

// fakeHub keeps what it is sent. answer decides on each post, nil accepts.
type fakeHub struct {
	mu         sync.Mutex
	answer     func(ctx context.Context, attempt int) error
	posts      []agentwire.Batch
	bodies     [][]byte // of posts
	at         []time.Time
	accepted   []agentwire.Batch
	open       int // posts without an answer yet
	mostOpen   int
	cursors    agentwire.Cursors
	cursorErrs []error // one per call, then success

	stores    bool // PostLogs does what the real hub does: it moves the cursors and drops what is not above them
	stored    []logdb.Record
	duplicate int
}

func (h *fakeHub) PostLogs(ctx context.Context, body []byte) (agentwire.BatchResult, error) {
	b, err := agentwire.DecodeBatch(bytes.NewReader(body))
	if err != nil {
		panic(err) // an error would be one more reason to retry
	}
	h.mu.Lock()
	h.posts, h.bodies, h.at = append(h.posts, b), append(h.bodies, bytes.Clone(body)), append(h.at, time.Now())
	h.open++
	h.mostOpen = max(h.mostOpen, h.open)
	attempt, answer := len(h.posts), h.answer
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.open--
	}()
	if answer != nil {
		if err := answer(ctx, attempt); err != nil {
			return agentwire.BatchResult{}, err
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.accepted = append(h.accepted, b)
	if h.stores {
		if err := ingest.Check(b); err != nil {
			panic(err)
		}
		res := ingest.Convert("host", b, h.cursors.Containers)
		h.stored, h.duplicate = append(h.stored, res.Records...), h.duplicate+res.Duplicate
		cursors := maps.Clone(h.cursors.Containers) // an agent may hold the old one
		if cursors == nil {
			cursors = map[string]agentwire.StreamCursors{}
		}
		maps.Copy(cursors, res.Cursors)
		h.cursors.Containers = cursors
	}
	return agentwire.BatchResult{Stored: b.Lines()}, nil
}

func (h *fakeHub) Cursors(context.Context) (agentwire.Cursors, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.cursorErrs) > 0 {
		err := h.cursorErrs[0]
		h.cursorErrs = h.cursorErrs[1:]
		return agentwire.Cursors{}, err
	}
	return h.cursors, nil
}

func (h *fakeHub) setAnswer(f func(ctx context.Context, attempt int) error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.answer = f
}

func (h *fakeHub) sent() ([]agentwire.Batch, []time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.posts), slices.Clone(h.at)
}

// texts is the accepted lines of a container, in order.
func (h *fakeHub) texts(id string) []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []string
	for _, b := range h.accepted {
		for _, c := range b.Containers {
			if c.ID == id {
				for _, l := range c.Lines {
					out = append(out, l.Text)
				}
			}
		}
	}
	return out
}

// messages is what a hub that stores has of a container or journal source, and how many lines came once more.
func (h *fakeHub) messages(name string) (out []string, duplicate int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, r := range h.stored {
		if r.Fields["container"] == name {
			out = append(out, r.Msg)
		}
	}
	return out, h.duplicate
}

// written is one entry of a fakeJournal; one without a text is below warn.
type written struct {
	source string
	line   agentwire.Line
}

// fakeJournal is a host's journal and the journalctl on it.
type fakeJournal struct {
	add chan written // to the open Follow
	say chan string  // it complains
	end chan error   // ends it

	mu      sync.Mutex
	entries []written // in the order they were written, whatever their time
	since   []time.Time
	at      []time.Time // of the Follow calls
}

func newJournal(entries ...written) *fakeJournal {
	return &fakeJournal{entries: entries, add: make(chan written), say: make(chan string), end: make(chan error)}
}

// append writes entries nobody is told of.
func (j *fakeJournal) append(entries ...written) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.entries = append(j.entries, entries...)
}

// follow is a journal.Follow: from the first entry at or after Since on, then everything behind it.
func (j *fakeJournal) follow(ctx context.Context, opt journal.Options,
	emit func(journal.Source, agentwire.Line) error) error {
	j.mu.Lock()
	j.since, j.at = append(j.since, opt.Since), append(j.at, time.Now())
	from := time.Unix(opt.Since.Unix(), 0)
	entries := slices.Clone(j.entries)
	j.mu.Unlock()
	read := func(w written) error {
		opt.Entry()
		if w.line.Text == "" {
			return nil
		}
		return emit(journal.Source{ID: agentwire.JournalIDPrefix + w.source, Name: w.source}, w.line)
	}
	if first := slices.IndexFunc(entries, func(w written) bool { return !w.line.TS.Before(from) }); first >= 0 {
		for _, w := range entries[first:] {
			if err := read(w); err != nil {
				return err
			}
		}
	}
	for {
		select {
		case w := <-j.add:
			j.append(w)
			if err := read(w); err != nil {
				return err
			}
		case line := <-j.say:
			opt.Complaint(line)
		case err := <-j.end:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// opened is the Since and the time of each Follow call, once everything has come to rest.
func (j *fakeJournal) opened() (since, at []time.Time) {
	synctest.Wait()
	j.mu.Lock()
	defer j.mu.Unlock()
	return slices.Clone(j.since), slices.Clone(j.at)
}

// options makes a pipeline read j.
func (j *fakeJournal) options(o *Options) {
	o.Journal = &JournalOptions{Dir: "/journal", Follow: j.follow}
}

// session is one Logs call, driven by the test.
type session struct {
	id    string
	opt   collect.LogOptions
	at    time.Time
	lines chan agentwire.Line
	end   chan error
}

// fakeRuntime is a container runtime without a socket.
type fakeRuntime struct {
	events chan collect.Event
	broken chan error // ends the open events stream

	mu       sync.Mutex
	states   []collect.State
	listErr  error
	lists    int
	streams  int           // Events calls
	gate     chan struct{} // if set, Events subscribes only once it is closed
	past     []happened    // replayed by Events
	sessions []*session
	taken    int
	written  map[string][]agentwire.Line // emitted at once by each Logs call that has no After
}

func newRuntime(states ...collect.State) *fakeRuntime {
	return &fakeRuntime{events: make(chan collect.Event), broken: make(chan error), states: states,
		written: map[string][]agentwire.Line{}}
}

func (r *fakeRuntime) List(context.Context) ([]collect.State, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lists++
	return slices.Clone(r.states), r.listErr
}

func (r *fakeRuntime) Logs(ctx context.Context, id string, opt collect.LogOptions,
	emit func(agentwire.Line) error) error {
	s := &session{id: id, opt: opt, at: time.Now(), lines: make(chan agentwire.Line), end: make(chan error)}
	r.mu.Lock()
	r.sessions = append(r.sessions, s)
	written := r.written[id]
	r.mu.Unlock()
	for _, l := range written {
		if err := emit(l); err != nil {
			return err
		}
	}
	for {
		select {
		case l := <-s.lines:
			if err := emit(l); err != nil {
				return err
			}
		case err := <-s.end:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// happened is an event nobody was subscribed for.
type happened struct {
	at    time.Time
	event collect.Event
}

// unseen lets events of container id happen while no stream is open.
func (r *fakeRuntime) unseen(id string, actions ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, a := range actions {
		r.past = append(r.past, happened{time.Now(), collect.Event{Action: a, ID: id}})
	}
}

// hold makes the next Events calls wait until the returned function is called.
func (r *fakeRuntime) hold() (release func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	gate := make(chan struct{})
	r.gate = gate
	return func() { close(gate) }
}

func (r *fakeRuntime) Events(ctx context.Context, since time.Time, emit func(collect.Event)) error {
	r.mu.Lock()
	r.streams++
	gate := r.gate
	r.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	r.mu.Lock()
	past := slices.Clone(r.past)
	r.mu.Unlock()
	for _, p := range past {
		if !since.IsZero() && !p.at.Before(since) {
			emit(p.event)
		}
	}
	for {
		select {
		case e := <-r.events:
			emit(e)
		case err := <-r.broken:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// set replaces what List answers.
func (r *fakeRuntime) set(states ...collect.State) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.states = states
}

func (r *fakeRuntime) looks() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lists
}

// opened returns the Logs calls since the last opened, once everything has come to rest.
func (r *fakeRuntime) opened() []*session {
	synctest.Wait()
	r.mu.Lock()
	defer r.mu.Unlock()
	out := slices.Clone(r.sessions[r.taken:])
	r.taken = len(r.sessions)
	return out
}

// open is opened when there must be exactly one call, for id.
func (r *fakeRuntime) open(t *testing.T, id string, follow bool) *session {
	t.Helper()
	got := r.opened()
	if len(got) != 1 || got[0].id != id || got[0].opt.Follow != follow {
		t.Fatalf("%d readers %s, want one of %s, follow %v", len(got), describe(got), id, follow)
	}
	return got[0]
}

// none fails the test when there was a Logs call.
func (r *fakeRuntime) none(t *testing.T, when string) {
	t.Helper()
	if got := r.opened(); len(got) != 0 {
		t.Fatalf("%s: readers %s, want none", when, describe(got))
	}
}

func describe(sessions []*session) string {
	var out []string
	for _, s := range sessions {
		out = append(out, fmt.Sprintf("%s(follow %v)", s.id, s.opt.Follow))
	}
	return strings.Join(out, ", ")
}

func state(id string, running bool) collect.State {
	return collect.State{Running: running, Container: agentwire.Container{Runtime: "docker", ID: id, Name: "n-" + id,
		Image: "i-" + id}}
}

// line is the n-th line of a log on stdout.
func line(n int) agentwire.Line {
	return agentwire.Line{TS: time.Date(2026, 1, 1, 0, 0, 0, n, time.UTC), Stream: agentwire.StreamStdout,
		Text: fmt.Sprintf("line %d", n)}
}

func lines(n int) (out []agentwire.Line, texts []string) {
	for i := range n {
		out = append(out, line(i))
		texts = append(texts, line(i).Text)
	}
	return out, texts
}

// perFull is how many of fullLines' lines make a full batch.
const perFull = agentwire.BatchBytes / agentwire.MaxLineBytes

// fullLines is lines of the greatest length.
func fullLines(n int) (out []agentwire.Line, texts []string) {
	out, texts = lines(n)
	for i := range out {
		texts[i] += strings.Repeat("x", agentwire.MaxLineBytes-len(texts[i]))
		out[i].Text = texts[i]
	}
	return out, texts
}

// logbook is a log for the tests to read.
type logbook struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logbook) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logbook) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// pipeline is a running Pipeline; stop ends it and waits for it.
type pipeline struct {
	*Pipeline
	log  *logbook
	stop func()
}

func launch(t *testing.T, hub Hub, rt *fakeRuntime, change func(*Options)) pipeline {
	t.Helper()
	book := &logbook{}
	opt := Options{Hub: hub, Runtimes: []Runtime{rt}, Backfill: 24 * time.Hour, Buffer: 8 << 20,
		Log: slog.New(slog.NewTextHandler(io.Writer(book), nil))}
	if change != nil {
		change(&opt)
	}
	p := New(opt)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.Run(ctx)
	}()
	stop := func() {
		cancel()
		<-done
	}
	t.Cleanup(stop)
	return pipeline{Pipeline: p, log: book, stop: stop}
}

var errDown = errors.New("connection refused")

func down(context.Context, int) error { return errDown }
