package httpapi

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/trick77/ship/kit/httpx"
	"github.com/trick77/ship/kit/logging"

	"github.com/trick77/smaug/internal/agentwire"
	"github.com/trick77/smaug/internal/ingest"
	"github.com/trick77/smaug/internal/logdb"
	"github.com/trick77/smaug/internal/store"
)

const (
	// maxBatches is how many batches are in work on the whole hub, at most one of them per host: each may hold
	// agentwire.MaxLogsRaw in memory several times over.
	maxBatches = 8
	// retryAfter is when an agent should send a batch again that the hub could not take now.
	retryAfter = 5 * time.Second
	// bodyTimeout and insertTimeout bound what a batch waits for while it holds its slot: the server has no read
	// timeout, and a peer that vanished without closing would keep the slot for ever.
	bodyTimeout   = 30 * time.Second
	insertTimeout = 30 * time.Second
)

// batchSlots is the hosts with a batch in work, and what earlier batches left to do. The zero value is ready.
type batchSlots struct {
	mu      sync.Mutex
	busy    map[int64]struct{}
	unsaved unsavedCursors
}

// take reserves the host's slot; false when it has a batch in work or the hub has maxBatches. free gives it back.
func (s *batchSlots) take(hostID int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, taken := s.busy[hostID]; taken || len(s.busy) >= maxBatches {
		return false
	}
	if s.busy == nil {
		s.busy = map[int64]struct{}{}
	}
	s.busy[hostID] = struct{}{}
	return true
}

func (s *batchSlots) free(hostID int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.busy, hostID)
}

// unsavedCursors is, per host, the cursors of lines the log store has while the database could not take them: without
// them each retry of the batch would be stored again. A restart loses them, at the price of that one batch twice. The
// zero value is ready; who changes a host's cursors holds its batch slot.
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
	if a.d.InsertLogs == nil || a.d.Patterns == nil {
		retryLater(w, "no log store")
		return
	}
	if !a.slots.take(h.ID) {
		retryLater(w, "busy")
		return
	}
	defer a.slots.free(h.ID)
	batch, ok := readBatch(w, r)
	if !ok {
		return
	}
	cursors, err := a.streamCursors(r.Context(), h)
	if err != nil {
		failed(w, r, err)
		return
	}
	// The enrolled name, never one the agent reports.
	res := ingest.Convert(h.Name, batch, cursors)
	// Patterns first: a crash in between leaves at most a pattern without lines, pruned later, never a line whose
	// pattern id is unknown.
	// Insert, then move the cursors: a crash in between stores one batch twice, the other order would lose it.
	if len(res.Records) > 0 {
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
	httpx.WriteJSON(w, http.StatusOK, agentwire.BatchResult{Stored: res.Stored, Duplicate: res.Duplicate})
}

func (a *api) insert(ctx context.Context, res ingest.Result) error {
	ctx, cancel := context.WithTimeout(ctx, insertTimeout)
	defer cancel()
	return a.d.InsertLogs(ctx, ingest.StreamFields, res.Records)
}

// readBatch reads and checks the request's batch; when it cannot, it answers and returns false. New's chain limits
// the body to agentwire.MaxLogsBody.
func readBatch(w http.ResponseWriter, r *http.Request) (agentwire.Batch, bool) {
	if !strings.EqualFold(r.Header.Get("Content-Encoding"), "gzip") {
		httpx.WriteError(w, http.StatusBadRequest, "Content-Encoding: gzip required")
		return agentwire.Batch{}, false
	}
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(bodyTimeout)) // not supported by a test's recorder
	b, err := agentwire.DecodeBatch(r.Body)
	// Off again: net/http watches the connection while the handler runs and would take the deadline for a gone client.
	_ = rc.SetReadDeadline(time.Time{})
	var overLimit *http.MaxBytesError
	switch {
	case errors.Is(err, agentwire.ErrTooLarge) || errors.As(err, &overLimit):
		httpx.WriteError(w, http.StatusRequestEntityTooLarge, "batch too large")
		return agentwire.Batch{}, false
	case errors.Is(err, os.ErrDeadlineExceeded):
		retryLater(w, "body not received in time") // a slow line, not a bad batch
		return agentwire.Batch{}, false
	case err != nil:
		httpx.WriteError(w, http.StatusBadRequest, "malformed batch")
		return agentwire.Batch{}, false
	}
	if err := ingest.Check(b); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return agentwire.Batch{}, false
	}
	return b, true
}

// getCursors tells an agent how far its host's containers are stored.
func (a *api) getCursors(w http.ResponseWriter, r *http.Request) {
	h, ok := a.agentHost(w, r)
	if !ok {
		return
	}
	cursors, err := a.streamCursors(r.Context(), h)
	if err != nil {
		failed(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, agentwire.Cursors{Containers: cursors})
}

// streamCursors is how far the host's containers are stored, by container id, never nil.
func (a *api) streamCursors(ctx context.Context, h store.Host) (map[string]agentwire.StreamCursors, error) {
	// Before the database is read: a batch may move them there meanwhile.
	unsaved := a.slots.unsaved.of(h)
	rows, err := a.d.Store.Cursors(ctx, h.ID)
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
