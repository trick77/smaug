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
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/trick77/ship/kit/waittest"

	"github.com/trick77/smaug/internal/agentwire"
	"github.com/trick77/smaug/internal/enroll"
	"github.com/trick77/smaug/internal/ingest"
	"github.com/trick77/smaug/internal/logdb"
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

func TestLogs_concurrency(t *testing.T) {
	entered, release := make(chan string), make(chan struct{})
	fx := newFixture(t, withInsert(func(_ context.Context, _ []string, rs []logdb.Record) error {
		select {
		case <-release:
		case entered <- rs[0].Fields["host"]:
			<-release
		}
		return nil
	}))
	token := func(i int) string { return fmt.Sprintf("agt_web%d", i) }
	for i := 2; i <= maxBatches+1; i++ {
		fx.addHost(t, fmt.Sprintf("web%d", i), token(i))
	}
	body := encode(t, batch())
	// In a goroutine: a batch that wrongly gets through hangs in the insert.
	atOnce := func(i int) *httptest.ResponseRecorder {
		t.Helper()
		answer := make(chan *httptest.ResponseRecorder, 1)
		go func() { answer <- fx.post(token(i), body) }()
		return waittest.Recv(t, "an answer while the others are blocked", answer)
	}
	codes := make(chan int, maxBatches)
	for i := 1; i <= maxBatches; i++ {
		go func() { codes <- fx.post(token(i), body).Code }()
		waittest.Recv(t, "a batch in the insert", entered)
		if i == 1 {
			wantRetry(t, "second batch of a host", atOnce(1))
		}
	}
	wantRetry(t, "a batch over the hub's limit", atOnce(maxBatches+1))
	close(release)
	for range maxBatches {
		if code := waittest.Recv(t, "a released batch", codes); code != http.StatusOK {
			t.Errorf("released batch = %d, want 200", code)
		}
	}
	for i := 1; i <= maxBatches+1; i++ {
		if rec := fx.post(token(i), body); rec.Code != http.StatusOK {
			t.Errorf("host %d after the release = %d, want 200", i, rec.Code)
		}
	}
}

// Wherever an agent goes away, its slot is free afterwards.
func TestLogs_agentGone(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	inserts := 0
	fx := newFixture(t, withInsert(func(ctx context.Context, _ []string, _ []logdb.Record) error {
		if inserts++; inserts > 1 {
			return nil
		}
		cancel()
		<-ctx.Done()
		return ctx.Err()
	}))
	body := encode(t, batch())
	fx.h.ServeHTTP(httptest.NewRecorder(), logsRequest(ctx, hostToken, bytes.NewReader(body)))
	fx.wantCursors(t, hostToken, map[string]agentwire.StreamCursors{})
	if rec := fx.post(hostToken, []byte("garbage")); rec.Code != http.StatusBadRequest {
		t.Errorf("after an agent gone in the insert = %d, want 400", rec.Code)
	}

	half := io.MultiReader(bytes.NewReader(body[:20]), iotest.ErrReader(io.ErrUnexpectedEOF))
	fx.h.ServeHTTP(httptest.NewRecorder(), logsRequest(t.Context(), hostToken, half))
	wantResult(t, fx.post(hostToken, body), agentwire.BatchResult{Stored: 3})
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
	return refusingFixture(t, "log_cursor", change...)
}

// refusingFixture is a fixture whose database takes no new row in table until writable is called.
func refusingFixture(t *testing.T, table string, change ...func(*Deps)) (fx *fixture, writable func()) {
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
	exec(`CREATE TRIGGER full BEFORE INSERT ON ` + table + ` BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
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

func TestLogs_patternsNotSaved(t *testing.T) {
	var recs []logdb.Record
	fx, writable := refusingFixture(t, "pattern", keep(&recs))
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

func TestLogs_storeFaultIs500(t *testing.T) {
	var fx *fixture
	fx = newFixture(t, withInsert(func(context.Context, []string, []logdb.Record) error { return fx.store.Close() }))
	if rec := fx.post(hostToken, encode(t, batch())); rec.Code != http.StatusInternalServerError {
		t.Errorf("cursors not stored = %d, want 500", rec.Code)
	}
}
