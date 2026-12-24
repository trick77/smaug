package httpapi

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/trick77/ship/kit/httpx"
	"github.com/trick77/ship/kit/logging"

	"github.com/trick77/smaug/internal/agentwire"
	"github.com/trick77/smaug/internal/ingest"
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

// batchSlots is the hosts with a batch in work. The zero value is ready.
type batchSlots struct {
	mu   sync.Mutex
	busy map[int64]struct{}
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
	if a.d.InsertLogs == nil {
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
	cursors, err := a.streamCursors(r.Context(), h.ID)
	if err != nil {
		failed(w, r, err)
		return
	}
	// The enrolled name, never one the agent reports.
	res := ingest.Convert(h.Name, batch, cursors)
	// Insert, then move the cursors: a crash in between stores one batch twice, the other order would lose it.
	if len(res.Records) > 0 {
		if err := a.insert(r.Context(), res); err != nil {
			a.d.Log.WarnContext(r.Context(), "log batch not stored", "host", h.Name, "records", len(res.Records),
				logging.Err(err))
			retryLater(w, "log store unavailable")
			return
		}
	}
	// The lines are stored: an agent that is gone by now must not make the hub store them again.
	err = a.d.Store.PutCursors(context.WithoutCancel(r.Context()), h.ID, logCursors(res.Cursors), a.d.Now())
	if errors.Is(err, store.ErrNoHost) {
		unauthorized(w) // removed since the token was looked up
		return
	}
	if err != nil {
		failed(w, r, err)
		return
	}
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
	cursors, err := a.streamCursors(r.Context(), h.ID)
	if err != nil {
		failed(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, agentwire.Cursors{Containers: cursors})
}

// streamCursors is the host's stored cursors by container id, never nil.
func (a *api) streamCursors(ctx context.Context, hostID int64) (map[string]agentwire.StreamCursors, error) {
	rows, err := a.d.Store.Cursors(ctx, hostID)
	if err != nil {
		return nil, err
	}
	out := map[string]agentwire.StreamCursors{}
	for _, c := range rows {
		sc := out[c.ContainerID]
		sc.Set(c.Stream, agentwire.Cursor{TS: c.TS, N: c.N})
		out[c.ContainerID] = sc
	}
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
