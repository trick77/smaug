package httpapi

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"github.com/trick77/ship/kit/waittest"

	"github.com/trick77/smaug/internal/agentwire"
	"github.com/trick77/smaug/internal/alert"
	"github.com/trick77/smaug/internal/enroll"
	"github.com/trick77/smaug/internal/ingest"
	"github.com/trick77/smaug/internal/logdb"
	"github.com/trick77/smaug/internal/meter"
	"github.com/trick77/smaug/internal/pattern"
	"github.com/trick77/smaug/internal/store"
)

// lineTS has a nanosecond part.
var lineTS = time.Date(2026, 12, 24, 9, 59, 58, 123456789, time.UTC)

type insertFunc = func(context.Context, []string, []logdb.Record) error

// withInsert makes f the log store's insert.
func withInsert(f insertFunc) func(*Deps) { return func(d *Deps) { d.InsertLogs = f } }

// keep appends every inserted record to recs.
func keep(recs *[]logdb.Record) func(*Deps) {
	return withInsert(func(_ context.Context, _ []string, rs []logdb.Record) error {
		*recs = append(*recs, rs...)
		return nil
	})
}

func line(n int, stream, text string) agentwire.Line {
	return agentwire.Line{TS: lineTS, N: n, Stream: stream, Text: text}
}

// batch is one container's lines, by default two of stdout and one of stderr.
func batch(lines ...agentwire.Line) agentwire.Batch {
	if len(lines) == 0 {
		lines = []agentwire.Line{line(0, "stdout", "a"), line(1, "stdout", "b"), line(0, "stderr", "c")}
	}
	return agentwire.Batch{Schema: agentwire.LogsSchema, Containers: []agentwire.ContainerLines{
		{ID: "c1", Name: "flow", Image: "flow:1", Runtime: "docker", Lines: lines}}}
}

// pack compresses raw at a gzip level.
func pack(t *testing.T, raw []byte, level int) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, level)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := zw.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func encode(t *testing.T, b agentwire.Batch) []byte {
	t.Helper()
	body, err := agentwire.EncodeBatch(b)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

// logsRequest is a post of a compressed batch.
func logsRequest(ctx context.Context, token string, body io.Reader) *http.Request {
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, agentwire.LogsPath, body)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Encoding", "gzip")
	return req
}

// post sends a compressed batch; safe outside the test goroutine.
func (fx *fixture) post(token string, body []byte) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	fx.h.ServeHTTP(rec, logsRequest(context.Background(), token, bytes.NewReader(body)))
	return rec
}

func wantResult(t *testing.T, rec *httptest.ResponseRecorder, want agentwire.BatchResult) {
	t.Helper()
	var got agentwire.BatchResult
	if rec.Code != http.StatusOK {
		t.Fatalf("logs = %d %s, want 200", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got != want {
		t.Errorf("result = %+v (%v), want %+v", got, err, want)
	}
}

func wantRetry(t *testing.T, what string, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") != "5" {
		t.Errorf("%s: %d, Retry-After %q, want 503 and 5", what, rec.Code, rec.Header().Get("Retry-After"))
	}
}

// wantCursors compares what the cursors endpoint answers token.
func (fx *fixture) wantCursors(t *testing.T, token string, want map[string]agentwire.StreamCursors) {
	t.Helper()
	rec := fx.do(http.MethodGet, agentwire.CursorsPath, "", "Authorization", "Bearer "+token)
	var got agentwire.Cursors
	if err := json.Unmarshal(rec.Body.Bytes(), &got); rec.Code != http.StatusOK || err != nil {
		t.Fatalf("cursors = %d %s", rec.Code, rec.Body)
	}
	if !reflect.DeepEqual(got.Containers, want) { // tells an empty map from null
		t.Errorf("cursors = %+v, want %+v", got.Containers, want)
	}
}

func (fx *fixture) addHost(t *testing.T, name, token string) {
	t.Helper()
	if err := fx.store.AddHost(t.Context(), name, enroll.Hash(token), fx.now); err != nil {
		t.Fatal(err)
	}
}

// stored is the cursors after batch().
func stored() map[string]agentwire.StreamCursors {
	return map[string]agentwire.StreamCursors{"c1": {Stdout: agentwire.Cursor{TS: lineTS, N: 1},
		Stderr: agentwire.Cursor{TS: lineTS, N: 0}}}
}

func TestLogs_storedOnce(t *testing.T) {
	var recs []logdb.Record
	var fields []string
	fx := newFixture(t, withInsert(func(_ context.Context, f []string, rs []logdb.Record) error {
		fields, recs = f, append(recs, rs...)
		return nil
	}))
	fx.addHost(t, "web2", "agt_web2")
	fx.wantCursors(t, hostToken, map[string]agentwire.StreamCursors{})

	wantResult(t, fx.post(hostToken, encode(t, batch())), agentwire.BatchResult{Stored: 3})
	if len(recs) != 3 || !reflect.DeepEqual(fields, ingest.StreamFields) {
		t.Fatalf("inserted %+v with stream fields %v", recs, fields)
	}
	for _, r := range recs {
		if r.Fields["host"] != "web1" || r.Fields["container"] != "flow" {
			t.Errorf("record %+v, want host web1 and container flow", r)
		}
	}
	fx.wantCursors(t, hostToken, stored())
	fx.wantCursors(t, "agt_web2", map[string]agentwire.StreamCursors{})

	wantResult(t, fx.post(hostToken, encode(t, batch())), agentwire.BatchResult{Duplicate: 3})
	if len(recs) != 3 {
		t.Errorf("the repeated batch was inserted: %+v", recs)
	}
	// Another host's cursors do not count.
	wantResult(t, fx.post("agt_web2", encode(t, batch())), agentwire.BatchResult{Stored: 3})
}

func TestLogs_storeDown(t *testing.T) {
	var recs []logdb.Record
	down := errors.New("down")
	fx := newFixture(t, withInsert(func(_ context.Context, _ []string, rs []logdb.Record) error {
		if down != nil {
			return down
		}
		recs = append(recs, rs...)
		return nil
	}))
	wantRetry(t, "log store down", fx.post(hostToken, encode(t, batch())))
	fx.wantCursors(t, hostToken, map[string]agentwire.StreamCursors{})
	down = nil
	wantResult(t, fx.post(hostToken, encode(t, batch())), agentwire.BatchResult{Stored: 3})
	if len(recs) != 3 {
		t.Errorf("records = %+v, want 3", recs)
	}
	fx.wantCursors(t, hostToken, stored())

	wantRetry(t, "no log store", newFixture(t).post(hostToken, encode(t, batch())))
}

func TestLogs_emptyLinesMoveTheCursor(t *testing.T) {
	fx := newFixture(t, withInsert(func(context.Context, []string, []logdb.Record) error {
		t.Error("inserted")
		return nil
	}))
	wantResult(t, fx.post(hostToken, encode(t, batch(line(4, "stderr", "")))), agentwire.BatchResult{})
	fx.wantCursors(t, hostToken, map[string]agentwire.StreamCursors{"c1": {Stderr: agentwire.Cursor{TS: lineTS, N: 4}}})
}

func TestLogs_unauthorized(t *testing.T) {
	var fx *fixture
	fx = newFixture(t, withInsert(func(ctx context.Context, _ []string, _ []logdb.Record) error {
		return fx.store.DeleteHost(ctx, "web1")
	}))
	for _, token := range []string{"", "agt_other", adminToken} {
		if rec := fx.post(token, encode(t, batch())); rec.Code != http.StatusUnauthorized {
			t.Errorf("logs with token %q = %d, want 401", token, rec.Code)
		}
		rec := fx.do(http.MethodGet, agentwire.CursorsPath, "", "Authorization", "Bearer "+token)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("cursors with token %q = %d, want 401", token, rec.Code)
		}
	}
	for _, path := range []string{agentwire.LogsPath, agentwire.CursorsPath} {
		method := map[string]string{agentwire.LogsPath: http.MethodPost, agentwire.CursorsPath: http.MethodGet}[path]
		if rec := fx.do(method, path, ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s without a token = %d, want 401", path, rec.Code)
		}
	}
	// The insert removes the host: between the token's lookup and the cursors.
	if rec := fx.post(hostToken, encode(t, batch())); rec.Code != http.StatusUnauthorized {
		t.Errorf("host removed meanwhile = %d, want 401", rec.Code)
	}
}

func TestLogs_refused(t *testing.T) {
	fx := newFixture(t, withInsert(func(context.Context, []string, []logdb.Record) error {
		t.Error("inserted")
		return nil
	}))
	wrong := batch()
	wrong.Schema = 2
	const tooLarge = http.StatusRequestEntityTooLarge
	for name, tc := range map[string]struct {
		body []byte
		code int
		want string
	}{
		"garbage":          {[]byte("garbage"), http.StatusBadRequest, "malformed"},
		"not JSON":         {pack(t, []byte("{"), gzip.BestSpeed), http.StatusBadRequest, "malformed"},
		"schema":           {encode(t, wrong), http.StatusBadRequest, "schema 2, want 1"},
		"body too large":   {pack(t, make([]byte, agentwire.MaxLogsBody), gzip.NoCompression), tooLarge, ""},
		"batch too large":  {pack(t, make([]byte, agentwire.MaxLogsRaw+1), gzip.BestSpeed), tooLarge, ""},
		"empty body":       {nil, http.StatusBadRequest, "malformed"},
		"truncated stream": {encode(t, batch())[:20], http.StatusBadRequest, "malformed"},
	} {
		if rec := fx.post(hostToken, tc.body); rec.Code != tc.code || !strings.Contains(rec.Body.String(), tc.want) {
			t.Errorf("%s: %d %s, want %d %q", name, rec.Code, rec.Body, tc.code, tc.want)
		}
	}
	raw, err := json.Marshal(batch())
	if err != nil {
		t.Fatal(err)
	}
	rec := fx.do(http.MethodPost, agentwire.LogsPath, string(raw), "Authorization", "Bearer "+hostToken)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "gzip") {
		t.Errorf("not compressed: %d %s, want 400", rec.Code, rec.Body)
	}
}

// Only the logs route takes more than agentwire.MaxBody.
func TestBodyLimits(t *testing.T) {
	var recs []logdb.Record
	fx := newFixture(t, keep(&recs))
	text := strings.Repeat("x", agentwire.MaxLineBytes)
	lines := make([]agentwire.Line, 2*agentwire.MaxBody/agentwire.MaxLineBytes)
	for i := range lines {
		lines[i] = line(i, "stdout", text)
	}
	raw, err := json.Marshal(batch(lines...))
	if err != nil {
		t.Fatal(err)
	}
	wantResult(t, fx.post(hostToken, pack(t, raw, gzip.NoCompression)), agentwire.BatchResult{Stored: len(lines)})

	h := validHello()
	h.Hostname = strings.Repeat("x", agentwire.MaxBody)
	if rec := fx.hello(t, hostToken, h); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("hello over 1 MiB = %d, want 413", rec.Code)
	}
}

// busyHub is a hub whose log store holds every insert until release. It lives in a synctest bubble: once synctest.Wait
// returns, a request without an answer is known to wait, in an insert or for a place. Only batches saving their
// cursors at once are different: SQLite sleeps while another one writes, so their answers need the clock to move.
type busyHub struct {
	*fixture
	release  chan struct{} // lets one insert end per element, all once closed
	requests sync.WaitGroup

	mu       sync.Mutex
	inserted map[string]int // records by host, counted when the insert starts
	inserts  int
}

// newBusyHub has the hosts 1 to maxBatches+1, a batch of each but the last in work; first are their answers.
func newBusyHub(t *testing.T, change ...func(*Deps)) (hub *busyHub, first []<-chan *httptest.ResponseRecorder) {
	t.Helper()
	hub = &busyHub{release: make(chan struct{}), inserted: map[string]int{}}
	hub.fixture = newFixture(t, append(change, withInsert(func(_ context.Context, _ []string, rs []logdb.Record) error {
		hub.mu.Lock()
		hub.inserts++
		hub.inserted[rs[0].Fields["host"]] += len(rs)
		hub.mu.Unlock()
		<-hub.release
		return nil
	}))...)
	t.Cleanup(func() { // a failed test's requests must end, or the bubble hangs
		select {
		case <-hub.release:
		default:
			close(hub.release)
		}
		hub.requests.Wait()
	})
	for i := 2; i <= maxBatches+1; i++ {
		hub.addHost(t, fmt.Sprintf("web%d", i), fmt.Sprintf("agt_web%d", i))
	}
	for i := 1; i <= maxBatches; i++ {
		first = append(first, hub.start(t, i, 0))
	}
	hub.wantInserts(t, maxBatches)
	return hub, first
}

// start posts host i's line n; the answer comes on the channel.
func (hub *busyHub) start(t *testing.T, i, n int) <-chan *httptest.ResponseRecorder {
	t.Helper()
	return hub.startContext(t.Context(), t, i, n)
}

func (hub *busyHub) startContext(ctx context.Context, t *testing.T, i, n int) <-chan *httptest.ResponseRecorder {
	t.Helper()
	req := logsRequest(ctx, fmt.Sprintf("agt_web%d", i), bytes.NewReader(encode(t, batch(line(n, "stdout", "x")))))
	answer := make(chan *httptest.ResponseRecorder, 1)
	hub.requests.Go(func() {
		rec := httptest.NewRecorder()
		hub.h.ServeHTTP(rec, req)
		answer <- rec
	})
	return answer
}

// wantInserts waits until want inserts were started and checks that there are no more.
func (hub *busyHub) wantInserts(t *testing.T, want int) {
	t.Helper()
	started := func() int {
		synctest.Wait()
		hub.mu.Lock()
		defer hub.mu.Unlock()
		return hub.inserts
	}
	waittest.For(t, fmt.Sprintf("%d inserts", want), func() bool { return started() >= want })
	if n := started(); n != want {
		t.Fatalf("%d inserts started, want %d", n, want)
	}
}

// answered is the answer that is there without the clock moving, nil while the request waits.
func answered(answer <-chan *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	synctest.Wait()
	select {
	case rec := <-answer:
		return rec
	default:
		return nil
	}
}

func wantWaiting(t *testing.T, what string, answer <-chan *httptest.ResponseRecorder) {
	t.Helper()
	if rec := answered(answer); rec != nil {
		t.Fatalf("%s: answered %d %s, want it to wait", what, rec.Code, rec.Body)
	}
}

func wantAnswered(t *testing.T, what string, answer <-chan *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	t.Helper()
	rec := answered(answer)
	if rec == nil {
		t.Fatalf("%s: waits, want an answer", what)
	}
	return rec
}

func TestLogs_fullHubQueues(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hub, first := newBusyHub(t)
		const last = maxBatches + 1
		wantRetry(t, "second batch of a host in work", wantAnswered(t, "same host", hub.start(t, 1, 1)))
		waiter := hub.start(t, last, 0)
		wantWaiting(t, "a batch over the hub's limit", waiter)
		hub.wantInserts(t, maxBatches)
		wantRetry(t, "second batch of a waiting host", wantAnswered(t, "same host", hub.start(t, last, 1)))
		wantWaiting(t, "the first batch of that host", waiter)

		hub.release <- struct{}{}
		hub.wantInserts(t, maxBatches+1)
		close(hub.release)
		wantResult(t, waittest.Recv(t, "the waiting batch", waiter), agentwire.BatchResult{Stored: 1})
		for _, answer := range first {
			wantResult(t, waittest.Recv(t, "a released batch", answer), agentwire.BatchResult{Stored: 1})
		}
		if n := hub.inserted[fmt.Sprintf("web%d", last)]; n != 1 {
			t.Errorf("%d records of the waiting host inserted, want 1", n)
		}
	})
}

func TestLogs_agentGoneWhileWaiting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hub, first := newBusyHub(t)
		const last = maxBatches + 1
		for range 2 { // the second shows the host's place free again
			ctx, cancel := context.WithCancel(t.Context())
			gone := hub.startContext(ctx, t, last, 0)
			wantWaiting(t, "a batch over the hub's limit", gone)
			cancel()
			wantAnswered(t, "a batch whose agent is gone", gone)
		}
		for range maxBatches {
			hub.release <- struct{}{}
		}
		for _, answer := range first {
			wantResult(t, waittest.Recv(t, "a released batch", answer), agentwire.BatchResult{Stored: 1})
		}
		hub.wantInserts(t, maxBatches)

		// Every place of the hub is free again, and no more than before.
		for i := 1; i <= maxBatches; i++ {
			hub.start(t, i, 1)
		}
		hub.wantInserts(t, 2*maxBatches)
		wantWaiting(t, "a batch over the hub's limit", hub.start(t, last, 0))
		hub.wantInserts(t, 2*maxBatches)
	})
}

func TestLogs_waitIsBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hub, _ := newBusyHub(t)
		const last = maxBatches + 1
		waiter := hub.start(t, last, 0)
		wantWaiting(t, "a batch over the hub's limit", waiter)
		time.Sleep(slotWait - 1)
		wantWaiting(t, "just before slotWait", waiter)
		time.Sleep(time.Nanosecond)
		wantRetry(t, "after slotWait", wantAnswered(t, "after slotWait", waiter))

		again := hub.start(t, last, 0)
		wantWaiting(t, "the same host again", again)
		hub.release <- struct{}{}
		hub.wantInserts(t, maxBatches+1)
		close(hub.release)
		wantResult(t, waittest.Recv(t, "the same host again", again), agentwire.BatchResult{Stored: 1})
	})
}

// A hub that shuts down lets no batch wait, but serves one that finds a place.
func TestLogs_stopping(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stopping := make(chan struct{})
		hub, first := newBusyHub(t, func(d *Deps) { d.Stopping = stopping })
		const last = maxBatches + 1
		waiter := hub.start(t, last, 0)
		wantWaiting(t, "a batch over the hub's limit", waiter)
		close(stopping)
		wantRetry(t, "the waiting batch", wantAnswered(t, "the waiting batch", waiter))
		again := wantAnswered(t, "a new batch on a full hub", hub.start(t, last, 0))
		wantRetry(t, "a new batch on a full hub", again)
		if !strings.Contains(again.Body.String(), "shutting down") { // "busy": the host's place was not given back
			t.Errorf("a new batch on a full hub: %s, want shutting down", again.Body)
		}
		hub.wantInserts(t, maxBatches)

		for range maxBatches {
			hub.release <- struct{}{}
		}
		for _, answer := range first {
			wantResult(t, waittest.Recv(t, "a batch in work", answer), agentwire.BatchResult{Stored: 1})
		}
		// All of the hub's places are free again, the waiting host's too, and no more than before.
		for i := 2; i <= last; i++ {
			hub.start(t, i, 1)
		}
		hub.wantInserts(t, 2*maxBatches)
		wantRetry(t, "full again", wantAnswered(t, "full again", hub.start(t, 1, 1)))
	})
}

// A batch must be answered before the agent gives up: 60 s is client.logsTimeout, which the hub must not import.
func TestLogs_answeredWithinTheAgentsTimeout(t *testing.T) {
	const agentTimeout = 60 * time.Second
	if sum := bodyTimeout + insertTimeout; sum >= agentTimeout {
		t.Errorf("a batch may take %s, want less than the agent's %s", sum, agentTimeout)
	}
	if slotWait >= bodyTimeout {
		t.Errorf("slotWait %s leaves no time for the body, bodyTimeout is %s", slotWait, bodyTimeout)
	}
}

// The wait for a place is taken off the time for the body.
func TestLogs_bodyDeadlineCountsTheWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hub, _ := newBusyHub(t)
		req := logsRequest(t.Context(), fmt.Sprintf("agt_web%d", maxBatches+1), bytes.NewReader(encode(t, batch())))
		rec := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
		answer := make(chan *httptest.ResponseRecorder, 1)
		start := time.Now()
		hub.requests.Go(func() {
			hub.h.ServeHTTP(rec, req)
			answer <- rec.ResponseRecorder
		})
		wantWaiting(t, "a batch over the hub's limit", answer)
		time.Sleep(slotWait / 2)
		hub.release <- struct{}{}
		hub.wantInserts(t, maxBatches+1)
		close(hub.release)
		wantResult(t, waittest.Recv(t, "the waiting batch", answer), agentwire.BatchResult{Stored: 3})
		if want := start.Add(bodyTimeout); len(rec.set) != 2 || !rec.set[0].Equal(want) {
			t.Errorf("read deadlines = %v, want %s first", rec.set, want)
		}
	})
}

// However a batch ends, its places are free afterwards: one left taken would show at the latest after maxBatches.
func TestLogs_placesFreed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var fault func() error
		fx := newFixture(t, withInsert(func(context.Context, []string, []logdb.Record) error { return fault() }))
		good := encode(t, batch())
		for _, tc := range []struct {
			name  string
			body  []byte
			fault func() error
			code  int
		}{
			{"bad body", []byte("garbage"), nil, http.StatusBadRequest},
			{"log store down", good, func() error { return errors.New("down") }, http.StatusServiceUnavailable},
			{"panic", good, func() error { panic("insert") }, http.StatusInternalServerError},
			{"stored", good, func() error { return nil }, http.StatusOK},
		} {
			fault = tc.fault
			start := time.Now()
			for range maxBatches + 1 {
				if rec := fx.post(hostToken, tc.body); rec.Code != tc.code {
					t.Fatalf("%s = %d %s, want %d", tc.name, rec.Code, rec.Body, tc.code)
				}
			}
			if waited := time.Since(start); waited != 0 {
				t.Fatalf("%s: a batch waited %s for a place", tc.name, waited)
			}
		}
	})
}

// The cursors of the batch's containers count among those of many others.
func TestLogs_hostWithManyContainers(t *testing.T) {
	var recs []logdb.Record
	fx := newFixture(t, keep(&recs))
	cursors := []store.LogCursor{{ContainerID: "c1", Stream: "stdout", TS: lineTS, N: 1}}
	for i := range 1000 {
		cursors = append(cursors, store.LogCursor{ContainerID: fmt.Sprintf("old%d", i), Stream: "stdout",
			TS: lineTS.Add(time.Hour)})
	}
	if err := fx.store.PutCursors(t.Context(), 1, cursors, fx.now); err != nil {
		t.Fatal(err)
	}
	b := batch(line(0, "stdout", "a"), line(1, "stdout", "b"), line(2, "stdout", "c"), line(0, "stderr", "d"))
	b.Containers = append(b.Containers, agentwire.ContainerLines{ID: "c2", Name: "netra", Image: "netra:1",
		Runtime: "docker", Lines: []agentwire.Line{line(0, "stdout", "e")}})
	wantResult(t, fx.post(hostToken, encode(t, b)), agentwire.BatchResult{Stored: 3, Duplicate: 2})
	var texts []string
	for _, r := range recs {
		texts = append(texts, r.Msg)
	}
	slices.Sort(texts)
	if want := []string{"c", "d", "e"}; !slices.Equal(texts, want) {
		t.Errorf("the log store got %q, want %q", texts, want)
	}
}

// Wherever an agent goes away, its places are free afterwards; during the insert its lines are stored, once.
func TestLogs_agentGone(t *testing.T) {
	gone, cancel := context.WithCancel(t.Context())
	defer cancel()
	var recs []logdb.Record
	fx := newFixture(t, withInsert(func(ctx context.Context, _ []string, rs []logdb.Record) error {
		cancel() // reaches every context made from the request's before it returns
		if err := ctx.Err(); err != nil {
			t.Errorf("the insert ends with the agent: %v", err)
			return err
		}
		if _, ok := ctx.Deadline(); !ok {
			t.Error("the insert has no time limit")
		}
		recs = append(recs, rs...)
		return nil
	}))
	body := encode(t, batch())
	fx.h.ServeHTTP(httptest.NewRecorder(), logsRequest(gone, hostToken, bytes.NewReader(body)))
	if gone.Err() == nil {
		t.Fatal("the agent did not go away during an insert")
	}
	fx.wantCursors(t, hostToken, stored())
	if rec := fx.post(hostToken, []byte("garbage")); rec.Code != http.StatusBadRequest {
		t.Errorf("after an agent gone in the insert = %d, want 400", rec.Code)
	}
	wantResult(t, fx.post(hostToken, body), agentwire.BatchResult{Duplicate: 3})
	if len(recs) != 3 {
		t.Errorf("the log store got %d lines, want each of the 3 once", len(recs))
	}

	next := encode(t, batch(line(2, "stdout", "d")))
	half := io.MultiReader(bytes.NewReader(next[:20]), iotest.ErrReader(io.ErrUnexpectedEOF))
	fx.h.ServeHTTP(httptest.NewRecorder(), logsRequest(t.Context(), hostToken, half))
	wantResult(t, fx.post(hostToken, next), agentwire.BatchResult{Stored: 1})
}

// Lines the log store has keep their cursors even when the agent did not wait for the answer.
func TestLogs_agentGoneAfterTheInsert(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	fx := newFixture(t, withInsert(func(context.Context, []string, []logdb.Record) error {
		cancel()
		return nil
	}))
	fx.h.ServeHTTP(httptest.NewRecorder(), logsRequest(ctx, hostToken, bytes.NewReader(encode(t, batch()))))
	fx.wantCursors(t, hostToken, stored())
}

// deadlineRecorder records the read deadlines a handler sets on the connection.
type deadlineRecorder struct {
	*httptest.ResponseRecorder
	set []time.Time
}

func (r *deadlineRecorder) SetReadDeadline(at time.Time) error {
	r.set = append(r.set, at)
	return nil
}

// A body that stalls ends at the read deadline and is asked for again: a 400 would make the agent drop the batch.
func TestLogs_bodyDeadline(t *testing.T) {
	fx := newFixture(t, withInsert(func(context.Context, []string, []logdb.Record) error { return nil }))
	rec := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
	fx.h.ServeHTTP(rec, logsRequest(t.Context(), hostToken, iotest.ErrReader(os.ErrDeadlineExceeded)))
	wantRetry(t, "stalled body", rec.ResponseRecorder)
	if len(rec.set) != 2 || rec.set[0].IsZero() || !rec.set[1].IsZero() {
		t.Errorf("read deadlines = %v, want one set and taken off again", rec.set)
	}
}

// readOnlyFixture is a fixture whose database refuses every cursor until writable is called.
func readOnlyFixture(t *testing.T, change ...func(*Deps)) (fx *fixture, writable func()) {
	t.Helper()
	return refusingFixture(t, "INSERT ON log_cursor", change...)
}

// refusingFixture is a fixture whose database refuses a kind of write, as in "INSERT ON host", until writable is called.
func refusingFixture(t *testing.T, write string, change ...func(*Deps)) (fx *fixture, writable func()) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "app.db")
	st, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	fx = newFixture(t, append(change, func(d *Deps) { d.Store, d.Patterns = st, newRegistry(t, st, d.Now) })...)
	fx.store = st
	fx.addHost(t, "web1", hostToken)
	exec := func(query string) {
		t.Helper()
		db, err := sql.Open("sqlite3", path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()
		if _, err := db.ExecContext(t.Context(), query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TRIGGER full BEFORE ` + write + ` BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
	return fx, func() { t.Helper(); exec(`DROP TRIGGER full`) }
}

// Lines the log store has are not stored again while the database takes no cursors, and those are saved later.
func TestLogs_cursorsNotSaved(t *testing.T) {
	var recs []logdb.Record
	fx, writable := readOnlyFixture(t, keep(&recs))
	saved := func() int {
		t.Helper()
		rows, err := fx.store.Cursors(t.Context(), 1)
		if err != nil {
			t.Fatal(err)
		}
		return len(rows)
	}
	want500 := func(what string, b agentwire.Batch) {
		t.Helper()
		if rec := fx.post(hostToken, encode(t, b)); rec.Code != http.StatusInternalServerError {
			t.Fatalf("%s = %d, want 500", what, rec.Code)
		}
	}
	for range 3 {
		want500("cursors not saved", batch())
	}
	want500("a further line", batch(line(1, "stdout", "b"), line(2, "stdout", "d")))
	var texts []string
	for _, r := range recs {
		texts = append(texts, r.Msg)
	}
	if want := []string{"a", "b", "c", "d"}; !reflect.DeepEqual(texts, want) {
		t.Errorf("the log store got %q, want each line once: %q", texts, want)
	}
	want := stored()
	want["c1"] = agentwire.StreamCursors{Stdout: agentwire.Cursor{TS: lineTS, N: 2}, Stderr: want["c1"].Stderr}
	fx.wantCursors(t, hostToken, want)
	if n := saved(); n != 0 {
		t.Fatalf("%d cursors saved: the fault does not work", n)
	}

	writable()
	wantResult(t, fx.post(hostToken, encode(t, batch())), agentwire.BatchResult{Duplicate: 3})
	if n := saved(); n != 2 || len(recs) != 4 {
		t.Errorf("%d cursors saved, %d records, want 2 and still 4", n, len(recs))
	}
	fx.wantCursors(t, hostToken, want)
}

// A batch of other containers in between does not lose the unsaved cursors.
func TestLogs_unsavedCursorsOfOtherContainers(t *testing.T) {
	var recs []logdb.Record
	fx, writable := readOnlyFixture(t, keep(&recs))
	other := batch(line(0, "stdout", "x"))
	other.Containers[0].ID = "c2"
	for _, b := range []agentwire.Batch{batch(), other} {
		if rec := fx.post(hostToken, encode(t, b)); rec.Code != http.StatusInternalServerError {
			t.Fatalf("cursors not saved = %d, want 500", rec.Code)
		}
	}
	writable()
	wantResult(t, fx.post(hostToken, encode(t, batch())), agentwire.BatchResult{Duplicate: 3})
	wantResult(t, fx.post(hostToken, encode(t, other)), agentwire.BatchResult{Duplicate: 1})
	if len(recs) != 4 {
		t.Errorf("%d records, want 4", len(recs))
	}
}

// A new host may get a removed one's id, but not its unsaved cursors.
func TestLogs_unsavedCursorsGoWithTheHost(t *testing.T) {
	var recs []logdb.Record
	fx, writable := readOnlyFixture(t, keep(&recs))
	if rec := fx.post(hostToken, encode(t, batch())); rec.Code != http.StatusInternalServerError {
		t.Fatalf("cursors not saved = %d, want 500", rec.Code)
	}
	if err := fx.store.DeleteHost(t.Context(), "web1"); err != nil {
		t.Fatal(err)
	}
	fx.now = fx.now.Add(time.Minute)
	fx.addHost(t, "web2", "agt_web2")
	fx.wantCursors(t, "agt_web2", map[string]agentwire.StreamCursors{})
	writable()
	wantResult(t, fx.post("agt_web2", encode(t, batch())), agentwire.BatchResult{Stored: 3})
}

// A line goes to the log store with its pattern's id, and the pattern's row is there before it.
func TestLogs_patterns(t *testing.T) {
	var recs []logdb.Record
	var fx *fixture
	fx = newFixture(t, withInsert(func(ctx context.Context, _ []string, rs []logdb.Record) error {
		for _, r := range rs {
			ps, err := fx.store.Patterns(ctx, []string{r.Fields[logdb.PatternField]})
			if err != nil || len(ps) != 1 || ps[0].Template != pattern.Mask(r.Msg) || !ps[0].FirstSeen.Equal(fx.now) {
				t.Errorf("%q is inserted with the patterns %+v, %v", r.Msg, ps, err)
			}
		}
		recs = append(recs, rs...)
		return nil
	}))
	const own = `{"@timestamp":"2026-12-24T09:59:58Z","message":"took 5 ms","log.level":"warn","service.name":"api","pattern":"x"}`
	wantResult(t, fx.post(hostToken, encode(t, batch(line(0, "stdout", "try 1"), line(1, "stdout", "try 2"),
		line(2, "stdout", own)))), agentwire.BatchResult{Stored: 3})
	raw := pattern.ID("flow", "", "try <*>", true)
	var got []string
	for _, r := range recs {
		got = append(got, r.Fields[logdb.PatternField])
	}
	if want := []string{raw, raw, pattern.ID("api", "warn", "took <*>", false)}; !reflect.DeepEqual(got, want) {
		t.Errorf("patterns = %v, want %v", got, want)
	}

	wantRetry(t, "no registry", newFixture(t, keep(&recs), func(d *Deps) { d.Patterns = nil }).
		post(hostToken, encode(t, batch())))
}

// Whether a new pattern is silent depends on when its line's host was enrolled; without notifications it always is.
func TestLogs_silentPatterns(t *testing.T) {
	var recs []logdb.Record
	for _, on := range []bool{false, true} {
		var enrolled time.Time
		fx := newFixture(t, keep(&recs), func(d *Deps) {
			if on {
				d.SilentPatterns = func(at time.Time) bool { enrolled = at; return false }
			}
		})
		wantResult(t, fx.post(hostToken, encode(t, batch(line(0, "stdout", "a")))), agentwire.BatchResult{Stored: 1})
		ps, err := fx.store.AllPatterns(t.Context())
		if err != nil || len(ps) != 1 || ps[0].Silent == on {
			t.Errorf("notifications %v: patterns = %+v, %v", on, ps, err)
		}
		if on && !enrolled.Equal(fx.now) {
			t.Errorf("asked for a host enrolled %v, want %v", enrolled, fx.now)
		}
	}
}

// journalBatch is a line of container flow and one of the journal's docker.service, their patterns named by text.
func journalBatch(n int, text string) agentwire.Batch {
	b := batch(line(n, "stdout", "flow "+text))
	b.Containers = append(b.Containers, agentwire.ContainerLines{ID: agentwire.JournalIDPrefix + "docker.service",
		Name: "docker.service", Runtime: agentwire.RuntimeJournal, Lines: []agentwire.Line{
			{TS: lineTS, N: 1<<40 + n, Stream: agentwire.StreamJournal, Level: "error", Text: "docker " + text}}})
	return b
}

// notifying is a hub whose own first day of notifications is over.
func notifying(d *Deps) {
	d.SilentPatterns = func(enrolled time.Time) bool { return d.Now().Before(enrolled.Add(alert.Learning)) }
}

// wantBegun checks how the patterns of journalBatch(…, text) began.
func (fx *fixture) wantBegun(t *testing.T, text string, containerQuiet, journalQuiet bool) {
	t.Helper()
	for id, quiet := range map[string]bool{
		pattern.ID("flow", "", "flow "+text, true):                  containerQuiet,
		pattern.ID("docker.service", "error", "docker "+text, true): journalQuiet,
	} {
		ps, err := fx.store.Patterns(t.Context(), []string{id})
		if err != nil || len(ps) != 1 {
			t.Fatalf("%s: patterns = %+v, %v", text, ps, err)
		}
		if p := ps[0]; p.Silent != quiet || (p.KnownAt != nil) != quiet {
			t.Errorf("%s of %s: silent %v, known at %v, want both %v", text, p.App, p.Silent, p.KnownAt, quiet)
		}
	}
}

// The journal of an old host has a first day of its own, which begins with the hello or else with the first line.
func TestLogs_journalLearning(t *testing.T) {
	for _, byHello := range []bool{true, false} {
		var recs []logdb.Record
		fx := newFixture(t, keep(&recs), notifying)
		fx.now = fx.now.Add(30 * 24 * time.Hour) // since web1 was enrolled
		begun := fx.now
		if byHello {
			h := validHello()
			h.Journal = true
			if rec := fx.hello(t, hostToken, h); rec.Code != http.StatusNoContent {
				t.Fatalf("hello = %d %s", rec.Code, rec.Body)
			}
		}
		post := func(n int, text string) {
			t.Helper()
			wantResult(t, fx.post(hostToken, encode(t, journalBatch(n, text))), agentwire.BatchResult{Stored: 2})
			if since := fx.host(t).JournalSince; since == nil || !since.Equal(begun) {
				t.Errorf("hello %v, %s: journal since %v, want %v", byHello, text, since, begun)
			}
		}
		post(0, "first")
		fx.wantBegun(t, "first", false, true)
		fx.now = begun.Add(alert.Learning - time.Second)
		post(1, "early")
		fx.wantBegun(t, "early", false, true)
		fx.now = begun.Add(alert.Learning)
		post(2, "late")
		fx.wantBegun(t, "late", false, false)
	}
}

// A quiet journal's first line comes long after the hello: its day is over, what it says is news.
func TestLogs_journalFirstLineLate(t *testing.T) {
	var recs []logdb.Record
	fx := newFixture(t, keep(&recs), notifying)
	h := validHello()
	h.Journal = true
	if rec := fx.hello(t, hostToken, h); rec.Code != http.StatusNoContent {
		t.Fatalf("hello = %d %s", rec.Code, rec.Body)
	}
	fx.now = fx.now.Add(alert.Learning)
	wantResult(t, fx.post(hostToken, encode(t, journalBatch(0, "late"))), agentwire.BatchResult{Stored: 2})
	fx.wantBegun(t, "late", false, false)
}

// Without its beginning saved the journal's day would start over with a later batch: the agent has to send this one again.
func TestLogs_journalSinceNotSaved(t *testing.T) {
	var recs []logdb.Record
	fx, writable := refusingFixture(t, "UPDATE OF journal_since ON host", keep(&recs))
	if rec := fx.post(hostToken, encode(t, journalBatch(0, "x"))); rec.Code != http.StatusInternalServerError || len(recs) != 0 {
		t.Errorf("not saved = %d with %d records, want 500 and none", rec.Code, len(recs))
	}
	wantResult(t, fx.post(hostToken, encode(t, batch(line(0, "stdout", "a")))), agentwire.BatchResult{Stored: 1})
	if since := fx.host(t).JournalSince; since != nil {
		t.Errorf("journal since %v without a journal line", since)
	}
	writable()
	wantResult(t, fx.post(hostToken, encode(t, journalBatch(1, "x"))), agentwire.BatchResult{Stored: 2})
}

func TestLogs_patternsNotSaved(t *testing.T) {
	var recs []logdb.Record
	fx, writable := refusingFixture(t, "INSERT ON pattern", keep(&recs))
	for range 2 {
		if rec := fx.post(hostToken, encode(t, batch())); rec.Code != http.StatusInternalServerError {
			t.Errorf("patterns not saved = %d, want 500", rec.Code)
		}
	}
	if len(recs) != 0 {
		t.Errorf("inserted without patterns: %+v", recs)
	}
	fx.wantCursors(t, hostToken, map[string]agentwire.StreamCursors{})
	writable()
	wantResult(t, fx.post(hostToken, encode(t, batch())), agentwire.BatchResult{Stored: 3})
	fx.wantCursors(t, hostToken, stored())
}

func TestLogs_patternOverflow(t *testing.T) {
	var recs []logdb.Record
	fx := newFixture(t, keep(&recs), func(d *Deps) {
		full := make([]store.Pattern, pattern.MaxPerApp)
		for i := range full {
			full[i] = store.Pattern{ID: fmt.Sprintf("%016x", i), App: "flow", Template: fmt.Sprint(i), FirstSeen: lineTS}
		}
		if err := d.Store.AddPatterns(t.Context(), full); err != nil {
			t.Fatal(err)
		}
		d.Patterns = newRegistry(t, d.Store, d.Now)
	})
	wantResult(t, fx.post(hostToken, encode(t, batch())), agentwire.BatchResult{Stored: 3})
	for _, r := range recs {
		if r.Fields[logdb.PatternField] != pattern.Overflow("flow") {
			t.Errorf("%q has pattern %s, want the overflow one", r.Msg, r.Fields[logdb.PatternField])
		}
	}
}

// noSaver is a database for a meter whose Run is not called.
type noSaver struct{}

func (noSaver) AddStatSample(context.Context, store.StatSample) error { return nil }

// withMeter gives the hub a meter on its clock, and m to read it.
func withMeter(m **meter.Meter) func(*Deps) {
	return func(d *Deps) {
		*m = meter.New(meter.Options{Store: noSaver{}, Now: d.Now, Log: d.Log})
		d.Meter = *m
	}
}

// wantCounted compares what the meter counted in its first interval, delays by bucket. Requests are left to
// TestAgentRequests_counted.
func wantCounted(t *testing.T, when string, m *meter.Meter, want store.StatSample, delays map[int]int64) {
	t.Helper()
	unsaved, err := m.Unsaved(func() error { return nil })
	if err != nil || len(unsaved) > 1 {
		t.Fatalf("%s: unsaved %+v, %v", when, unsaved, err)
	}
	got := store.StatSample{DelayCounts: make([]int64, meter.Buckets)}
	if len(unsaved) > 0 {
		got = unsaved[0]
	}
	got.Requests = 0
	want.Time, want.DelayCounts = got.Time, make([]int64, meter.Buckets)
	for i, n := range delays {
		want.DelayCounts[i] = n
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s: counted %+v, want %+v", when, got, want)
	}
}

// Every route of the agents counts, whatever the answer, but only with a host's token.
func TestAgentRequests_counted(t *testing.T) {
	var m *meter.Meter
	down := errors.New("down")
	fx := newFixture(t, withInsert(func(context.Context, []string, []logdb.Record) error { return down }), withMeter(&m))
	cursors := func(token string) *httptest.ResponseRecorder {
		return fx.do(http.MethodGet, agentwire.CursorsPath, "", "Authorization", "Bearer "+token)
	}
	var want int64
	for _, tc := range []struct {
		what  string
		do    func() *httptest.ResponseRecorder
		code  int
		count int64
	}{
		{"hello", func() *httptest.ResponseRecorder { return fx.hello(t, hostToken, validHello()) }, http.StatusNoContent, 1},
		{"cursors", func() *httptest.ResponseRecorder { return cursors(hostToken) }, http.StatusOK, 1},
		{"batch to retry", func() *httptest.ResponseRecorder { return fx.post(hostToken, encode(t, batch(line(0, "stdout", "a")))) },
			http.StatusServiceUnavailable, 1},
		{"bad batch", func() *httptest.ResponseRecorder { return fx.post(hostToken, []byte("garbage")) }, http.StatusBadRequest, 1},
		{"unknown token", func() *httptest.ResponseRecorder { return cursors("agt_other") }, http.StatusUnauthorized, 0},
		{"no token", func() *httptest.ResponseRecorder { return fx.do(http.MethodPost, agentwire.Path, "{}") }, http.StatusUnauthorized, 0},
	} {
		if rec := tc.do(); rec.Code != tc.code {
			t.Errorf("%s = %d, want %d", tc.what, rec.Code, tc.code)
		}
		want += tc.count
		unsaved, err := m.Unsaved(func() error { return nil })
		if err != nil || len(unsaved) != 1 || unsaved[0].Requests != want {
			t.Errorf("%s: counted %+v, %v, want %d requests", tc.what, unsaved, err, want)
		}
	}
}

func TestLogs_counted(t *testing.T) {
	var recs []logdb.Record
	var m *meter.Meter
	fx := newFixture(t, keep(&recs), withMeter(&m))
	// It is 10:00:00: the raw lines are 1.9 s late, the ECS line 50 ms by its own time.
	b := batch(line(0, "stdout", "a"), line(1, "stdout", ""),
		line(2, "stdout", `{"@timestamp":"2026-12-24T09:59:59.950Z","message":"b"}`))
	b.Masked = 2
	wantResult(t, fx.post(hostToken, encode(t, b)), agentwire.BatchResult{Stored: 2})
	want := store.StatSample{BatchesOK: 1, Lines: 2, ECS: 1, Raw: 1, Masked: 2}
	wantCounted(t, "a new batch", m, want, map[int]int64{0: 1, 5: 1})

	wantResult(t, fx.post(hostToken, encode(t, b)), agentwire.BatchResult{Duplicate: 3})
	want.BatchesOK, want.Duplicates = 2, 3
	wantCounted(t, "the same again", m, want, map[int]int64{0: 1, 5: 1})

	b.Containers[0].Lines = append(b.Containers[0].Lines, line(3, "stdout", "c"))
	wantResult(t, fx.post(hostToken, encode(t, b)), agentwire.BatchResult{Stored: 1, Duplicate: 3})
	want = store.StatSample{BatchesOK: 3, Lines: 3, Duplicates: 6, ECS: 1, Raw: 2, Masked: 4}
	wantCounted(t, "one more line", m, want, map[int]int64{0: 1, 5: 2})
}

// Only what the agent drops for good is refused; what it sends again counts then.
func TestLogs_countedRefused(t *testing.T) {
	var m *meter.Meter
	down := errors.New("down")
	fx := newFixture(t, withInsert(func(context.Context, []string, []logdb.Record) error { return down }), withMeter(&m))
	fx.post("agt_other", []byte("garbage"))
	wantRetry(t, "log store down", fx.post(hostToken, encode(t, batch())))
	wantCounted(t, "no batch taken or refused", m, store.StatSample{}, nil)

	wrong := batch()
	wrong.Schema = 2
	fx.post(hostToken, []byte("garbage"))
	fx.post(hostToken, encode(t, wrong))
	fx.do(http.MethodPost, agentwire.LogsPath, "{}", "Authorization", "Bearer "+hostToken) // not compressed
	fx.post(hostToken, pack(t, make([]byte, agentwire.MaxLogsRaw+1), gzip.BestSpeed))
	wantCounted(t, "four bad ones", m, store.StatSample{BatchesRefused: 4}, nil)
	good := encode(t, batch())
	fx.post(hostToken, good[:len(good)/2]) // half a batch, received whole
	wantCounted(t, "a fifth", m, store.StatSample{BatchesRefused: 5}, nil)
}

// A connection that broke says nothing about the batch.
func TestLogs_brokenConnectionNotCounted(t *testing.T) {
	var m *meter.Meter
	fx := newFixture(t, withInsert(func(context.Context, []string, []logdb.Record) error { return nil }), withMeter(&m))
	good := encode(t, batch())
	cut := func(err error) io.Reader {
		return io.MultiReader(bytes.NewReader(good[:len(good)/2]), iotest.ErrReader(err))
	}
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	for name, req := range map[string]*http.Request{
		"body cut off":     logsRequest(t.Context(), hostToken, cut(io.ErrUnexpectedEOF)),
		"connection reset": logsRequest(t.Context(), hostToken, cut(errors.New("connection reset by peer"))),
		"deadline":         logsRequest(t.Context(), hostToken, cut(os.ErrDeadlineExceeded)),
		"agent gone":       logsRequest(gone, hostToken, strings.NewReader("garbage")),
	} {
		rec := httptest.NewRecorder()
		fx.h.ServeHTTP(rec, req)
		if rec.Code < 400 {
			t.Errorf("%s = %d, want an error", name, rec.Code)
		}
		wantCounted(t, name, m, store.StatSample{}, nil)
	}
}

// BenchmarkTallyOf measures what counting adds to a full batch.
func BenchmarkTallyOf(b *testing.B) {
	res := ingest.Result{Records: make([]logdb.Record, agentwire.BatchLines), Stored: agentwire.BatchLines,
		Patterns: make([]pattern.Candidate, agentwire.BatchLines)}
	for i := range res.Records {
		res.Records[i].Time, res.Patterns[i].Raw = lineTS.Add(time.Duration(i)*time.Millisecond), i%2 == 0
	}
	now := lineTS.Add(time.Minute)
	b.ReportAllocs()
	for b.Loop() {
		tallyOf(res, 1, now)
	}
}

func TestLogs_storeFaultIs500(t *testing.T) {
	var fx *fixture
	fx = newFixture(t, withInsert(func(context.Context, []string, []logdb.Record) error { return fx.store.Close() }))
	if rec := fx.post(hostToken, encode(t, batch())); rec.Code != http.StatusInternalServerError {
		t.Errorf("cursors not stored = %d, want 500", rec.Code)
	}
}
