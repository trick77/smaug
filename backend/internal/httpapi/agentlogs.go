package httpapi

import (
	"context"
	"errors"
	"io"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/trick77/ship/kit/httpx"
	"github.com/trick77/ship/kit/logging"

	"github.com/trick77/smaug/internal/agentwire"
	"github.com/trick77/smaug/internal/alert"
	"github.com/trick77/smaug/internal/ingest"
	"github.com/trick77/smaug/internal/logdb"
	"github.com/trick77/smaug/internal/meter"
	"github.com/trick77/smaug/internal/pattern"
	"github.com/trick77/smaug/internal/store"
)

const (
	// maxBatches is how many batches are in work on the whole hub: each may hold agentwire.MaxLogsRaw in memory
	// several times over.
	maxBatches = 8
	// slotWait is how long a batch waits for one of these places. Waiting costs no memory, the body is not read yet. It
	// also bounds how long an agent gone meanwhile blocks its host: net/http watches an HTTP/1 connection only once the
	// body is read.
	slotWait = 10 * time.Second
	// retryAfter is when an agent should send a batch again that the hub could not take now.
	retryAfter = 5 * time.Second
	// bodyTimeout bounds the wait for a place and reading the body together, insertTimeout the insert: the server has no
	// read timeout, and a peer that vanished without closing would keep its places for ever. Their sum, 55 s, stays
	// under the 60 s the agent waits for its answer: one that gives up earlier sends a batch again that is still in
	// work.
	bodyTimeout   = 25 * time.Second
	insertTimeout = 30 * time.Second
)

// batchSlots is the places batches take, and what earlier batches left to do. A batch takes its host's place first,
// never waiting: an agent that retries while its request still waits must not get a second batch in. Then it waits for
// one of the hub's. The zero value is ready.
type batchSlots struct {
	mu      sync.Mutex
	hosts   map[int64]struct{} // with a batch in work or waiting
	hub     chan struct{}      // holds an element per batch in work; made by the first takeHost
	unsaved unsavedCursors
}

// takeHost reserves the host's place; false when it has a batch in the hub. freeHost gives it back.
func (s *batchSlots) takeHost(hostID int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hosts == nil {
		s.hosts, s.hub = map[int64]struct{}{}, make(chan struct{}, maxBatches)
	}
	if _, taken := s.hosts[hostID]; taken {
		return false
	}
	s.hosts[hostID] = struct{}{}
	return true
}

func (s *batchSlots) freeHost(hostID int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.hosts, hostID)
}

// takeHub takes one of the hub's places, for a holder of a host's; freeHub gives it back. On a full hub it waits up to
// slotWait; false when none got free, ctx ended or stopping closed.
func (s *batchSlots) takeHub(ctx context.Context, stopping <-chan struct{}) bool {
	select {
	case s.hub <- struct{}{}:
		return true
	default:
	}
	timeout := time.NewTimer(slotWait)
	defer timeout.Stop()
	select {
	case s.hub <- struct{}{}:
		// select picks at random when a place gets free as the hub stops.
		if closed(stopping) {
			s.freeHub()
			return false
		}
		return true
	case <-timeout.C:
	case <-ctx.Done():
	case <-stopping:
	}
	return false
}

// closed reports whether ch, on which nothing is sent, is closed; a nil one never is.
func closed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func (s *batchSlots) freeHub() { <-s.hub }

// unsavedCursors is, per host, the cursors of lines the log store has while the database could not take them: without
// them each retry of the batch would be stored again. A restart loses them, at the price of that one batch twice. The
// zero value is ready; who changes a host's cursors holds its place in batchSlots.
type unsavedCursors struct {
	mu    sync.Mutex
	hosts map[int64]hostCursors
}

type hostCursors struct {
	enrolled time.Time // the database gives a removed host's id away again
	cursors  map[string]agentwire.StreamCursors
}

// of is a copy of the host's cursors, never nil.
func (u *unsavedCursors) of(h store.Host) map[string]agentwire.StreamCursors {
	u.mu.Lock()
	defer u.mu.Unlock()
	out := map[string]agentwire.StreamCursors{}
	if c := u.hosts[h.ID]; c.enrolled.Equal(h.CreatedAt) {
		maps.Copy(out, c.cursors)
	}
	return out
}

func (u *unsavedCursors) keep(h store.Host, cursors map[string]agentwire.StreamCursors) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.hosts == nil {
		u.hosts = map[int64]hostCursors{}
	}
	u.hosts[h.ID] = hostCursors{enrolled: h.CreatedAt, cursors: cursors}
}

func (u *unsavedCursors) drop(h store.Host) {
	u.mu.Lock()
	defer u.mu.Unlock()
	delete(u.hosts, h.ID)
}

// raise moves the cursors in to up to those of from, never back.
func raise(to, from map[string]agentwire.StreamCursors) {
	for id, sc := range from {
		cur := to[id]
		for _, stream := range []string{agentwire.StreamStdout, agentwire.StreamStderr} {
			if c := sc.Of(stream); cur.Of(stream).Less(c) {
				cur.Set(stream, c)
			}
		}
		to[id] = cur
	}
}

// retryLater answers 503: the agent keeps the batch and sends it again.
func retryLater(w http.ResponseWriter, msg string) {
	httpx.SetRetryAfter(w, retryAfter)
	httpx.WriteError(w, http.StatusServiceUnavailable, msg)
}

// postLogs takes a batch of an agent's log lines and stores those above the cursors.
func (a *api) postLogs(w http.ResponseWriter, r *http.Request) {
	h, ok := a.agentHost(w, r)
	if !ok {
		return
	}
	bodyDeadline := time.Now().Add(bodyTimeout) // the wait for a place counts
	if a.d.InsertLogs == nil || a.d.Patterns == nil {
		retryLater(w, "no log store")
		return
	}
	if !a.slots.takeHost(h.ID) {
		retryLater(w, "busy")
		return
	}
	defer a.slots.freeHost(h.ID)
	if !a.slots.takeHub(r.Context(), a.d.Stopping) {
		msg := "busy"
		if closed(a.d.Stopping) {
			msg = "shutting down"
		}
		retryLater(w, msg)
		return
	}
	defer a.slots.freeHub()
	batch, ok := a.readBatch(w, r, bodyDeadline)
	if !ok {
		return
	}
	// Only the batch's containers: a host may have cursors of many removed ones.
	cursors, err := a.streamCursors(r.Context(), h, func(ctx context.Context, hostID int64) ([]store.LogCursor, error) {
		ids := make([]string, len(batch.Containers))
		for i, c := range batch.Containers {
			ids[i] = c.ID
		}
		return a.d.Store.CursorsOf(ctx, hostID, ids)
	})
	if err != nil {
		failed(w, r, err)
		return
	}
	// The enrolled name, never one the agent reports.
	res := ingest.Convert(h.Name, batch, cursors)
	// Patterns first: a crash in between leaves at most a pattern without lines, pruned later, never a line whose
	// pattern id is unknown.
	// Insert, then move the cursors: a crash in between stores one batch twice, the other order would lose it.
	// An agent gone during the insert does not end it: the store may have the lines already, and without the cursors a
	// retry would store them twice. Price: its place stays taken for up to insertTimeout.
	if len(res.Records) > 0 {
		now := a.d.Now()
		if h.JournalSince == nil && hasJournal(batch) {
			if err := a.d.Store.SetJournalSince(r.Context(), h.ID, now); err != nil {
				failed(w, r, err)
				return
			}
			h.JournalSince = &now
		}
		a.setArrivals(res, h, now)
		ids, err := a.d.Patterns.Assign(r.Context(), res.Patterns)
		if err != nil {
			failed(w, r, err) // the agent keeps the batch and sends it again
			return
		}
		for i, id := range ids {
			res.Records[i].Fields[logdb.PatternField] = id
		}
		if err := a.insert(r.Context(), res); err != nil {
			a.d.Log.WarnContext(r.Context(), "log batch not stored", "host", h.Name, "records", len(res.Records),
				logging.Err(err))
			retryLater(w, "log store unavailable")
			return
		}
	}
	// The lines are stored: an agent that is gone by now must not make the hub store them again, nor must a database
	// that takes no writes.
	moved := a.slots.unsaved.of(h)
	raise(moved, res.Cursors)
	err = a.d.Store.PutCursors(context.WithoutCancel(r.Context()), h.ID, logCursors(moved), a.d.Now())
	if errors.Is(err, store.ErrNoHost) {
		a.slots.unsaved.drop(h)
		unauthorized(w) // removed since the token was looked up
		return
	}
	if err != nil {
		a.slots.unsaved.keep(h, moved)
		failed(w, r, err)
		return
	}
	a.slots.unsaved.drop(h)
	if a.d.Meter != nil {
		a.d.Meter.Accepted(tallyOf(res, batch.Masked, a.d.Now()))
	}
	httpx.WriteJSON(w, http.StatusOK, agentwire.BatchResult{Stored: res.Stored, Duplicate: res.Duplicate})
}

func hasJournal(b agentwire.Batch) bool {
	return slices.ContainsFunc(b.Containers, func(c agentwire.ContainerLines) bool {
		return c.Runtime == agentwire.RuntimeJournal
	})
}

// setArrivals says how the new ones of h's patterns begin at now. The journal of a host enrolled long ago is as new as a
// new host is: at first everything in it would be a new problem.
func (a *api) setArrivals(res ingest.Result, h store.Host, now time.Time) {
	host := pattern.Arrival{
		Silent: a.d.SilentPatterns == nil || a.d.SilentPatterns(h.CreatedAt),
		Known:  now.Before(h.CreatedAt.Add(alert.Learning)),
	}
	journal := host
	if h.JournalSince != nil && now.Before(h.JournalSince.Add(alert.Learning)) {
		journal = pattern.Arrival{Silent: true, Known: true}
	}
	for i := range res.Patterns {
		if res.Journal[i] {
			res.Patterns[i].Arrival = journal
		} else {
			res.Patterns[i].Arrival = host
		}
	}
}

// tallyOf is what an accepted batch adds to the hub's measurements at now. masked is the batch's sum: a wholly repeated
// batch leaves it out, a partly repeated one counts all of it, nothing says which lines they were.
func tallyOf(res ingest.Result, masked int, now time.Time) meter.Tally {
	t := meter.Tally{Lines: int64(res.Stored), Duplicates: int64(res.Duplicate)}
	for i := range res.Records {
		t.Observe(now.Sub(res.Records[i].Time))
		if res.Patterns[i].Raw {
			t.Raw++
		}
	}
	t.ECS = t.Lines - t.Raw
	if res.Stored > 0 {
		t.Masked = int64(masked)
	}
	return t
}

func (a *api) insert(ctx context.Context, res ingest.Result) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), insertTimeout)
	defer cancel()
	return a.d.InsertLogs(ctx, ingest.StreamFields, res.Records)
}

// faultReader notes whether reading r failed before its end, other than at the size limit. The decoder's error does not
// tell: a body cut off by the connection and a whole one with half a batch in it are both an unexpected EOF there.
type faultReader struct {
	r     io.Reader
	broke bool
}

func (f *faultReader) Read(p []byte) (int, error) {
	n, err := f.r.Read(p)
	var overLimit *http.MaxBytesError
	if err != nil && err != io.EOF && !errors.As(err, &overLimit) {
		f.broke = true
	}
	return n, err
}

// readBatch reads the request's batch until deadline and checks it; when it cannot, it answers and returns false. New's
// chain limits the body to agentwire.MaxLogsBody.
func (a *api) readBatch(w http.ResponseWriter, r *http.Request, deadline time.Time) (agentwire.Batch, bool) {
	body := &faultReader{r: r.Body}
	// For good: the agent drops the batch. Counted unless the connection broke, which says nothing about the batch.
	refuse := func(status int, msg string) (agentwire.Batch, bool) {
		if a.d.Meter != nil && !body.broke && r.Context().Err() == nil {
			a.d.Meter.Refused()
		}
		httpx.WriteError(w, status, msg)
		return agentwire.Batch{}, false
	}
	if !strings.EqualFold(r.Header.Get("Content-Encoding"), "gzip") {
		return refuse(http.StatusBadRequest, "Content-Encoding: gzip required")
	}
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(deadline) // not supported by a test's recorder
	b, err := agentwire.DecodeBatch(body)
	// Off again: net/http watches the connection while the handler runs and would take the deadline for a gone client.
	_ = rc.SetReadDeadline(time.Time{})
	var overLimit *http.MaxBytesError
	switch {
	case errors.Is(err, agentwire.ErrTooLarge) || errors.As(err, &overLimit):
		return refuse(http.StatusRequestEntityTooLarge, "batch too large")
	case errors.Is(err, os.ErrDeadlineExceeded):
		retryLater(w, "body not received in time") // a slow line, not a bad batch
		return agentwire.Batch{}, false
	case err != nil:
		return refuse(http.StatusBadRequest, "malformed batch")
	}
	if err := ingest.Check(b); err != nil {
		return refuse(http.StatusBadRequest, err.Error())
	}
	return b, true
}

// getCursors tells an agent how far its host's containers are stored.
func (a *api) getCursors(w http.ResponseWriter, r *http.Request) {
	h, ok := a.agentHost(w, r)
	if !ok {
		return
	}
	cursors, err := a.streamCursors(r.Context(), h, a.d.Store.Cursors)
	if err != nil {
		failed(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, agentwire.Cursors{Containers: cursors})
}

// streamCursors is how far the host's containers are stored, by container id, never nil: those read takes from the
// database, and every unsaved one.
func (a *api) streamCursors(ctx context.Context, h store.Host,
	read func(ctx context.Context, hostID int64) ([]store.LogCursor, error),
) (map[string]agentwire.StreamCursors, error) {
	// Before the database is read: a batch may move them there meanwhile.
	unsaved := a.slots.unsaved.of(h)
	rows, err := read(ctx, h.ID)
	if err != nil {
		return nil, err
	}
	out := map[string]agentwire.StreamCursors{}
	for _, c := range rows {
		sc := out[c.ContainerID]
		sc.Set(c.Stream, agentwire.Cursor{TS: c.TS, N: c.N})
		out[c.ContainerID] = sc
	}
	raise(out, unsaved)
	return out, nil
}

// logCursors is cursors as the store takes them, without the streams that have none.
func logCursors(cursors map[string]agentwire.StreamCursors) []store.LogCursor {
	var out []store.LogCursor
	for id, sc := range cursors {
		for _, stream := range []string{agentwire.StreamStdout, agentwire.StreamStderr} {
			if c := sc.Of(stream); !c.IsZero() {
				out = append(out, store.LogCursor{ContainerID: id, Stream: stream, TS: c.TS, N: c.N})
			}
		}
	}
	return out
}
