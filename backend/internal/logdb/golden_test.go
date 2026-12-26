package logdb

import (
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/trick77/ship/kit/waittest"
)

// goldenRecords holds each odd string as a message and as a field.
func goldenRecords() []Record {
	ts := time.Date(2026, 12, 24, 10, 0, 0, 123456789, time.UTC)
	recs := []Record{
		{Time: ts, Msg: "no fields"},
		{Time: ts.In(time.FixedZone("CET", 3600)), Msg: "another zone", Fields: map[string]string{}},
		{Time: ts.Truncate(time.Second), Msg: "whole second", Fields: map[string]string{"empty": "", "host": "web1"}},
		{Time: ts.Truncate(time.Millisecond), Msg: "milliseconds", Fields: map[string]string{"log.level": "info", "labels.n": "3"}},
		{Time: ts, Msg: "odd names", Fields: map[string]string{`q"b\s`: "1", "<&>": "2", "é\n\u2028": "3", "x\xffy": "4", " ": "5"}},
	}
	for _, s := range []string{
		"<b> & 'c'", `say "hi"`, `C:\dir\n`, "a\nb\rc\td", "\x00\x01\b\f\v\x1b[31m\x1f\x7f", "x\xffy", "\xe2\x82", "\xed\xa0\x80",
		"a\u2028b\u2029c", "grüezi € 𝄞 日本語", "\ufffd as such", "\ufeff\u0085\u00a0", `{"a":"b\n"}`, "/", strings.Repeat("<ä\"", 3000),
	} {
		recs = append(recs, Record{Time: ts, Msg: s, Fields: map[string]string{"labels.odd": s, "host": "web1"}})
	}
	return recs
}

// insertedLine is one line of an insert body, its strings as sent.
func insertedLine(t *testing.T, raw string) (decoded map[string]string, sent map[string]string) {
	t.Helper()
	var values map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &values); err != nil {
		t.Fatalf("%v in %.200s", err, raw)
	}
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		t.Fatalf("%v in %.200s", err, raw)
	}
	sent = map[string]string{}
	for k, v := range values {
		sent[k] = string(v)
	}
	return decoded, sent
}

func TestGolden_insert(t *testing.T) {
	type request struct {
		method, path, query, contentType, body string
		err                                    error
	}
	requests := make(chan request, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		requests <- request{r.Method, r.URL.Path, r.URL.Query().Encode(), r.Header.Get("Content-Type"), string(body), err}
	}))
	defer srv.Close()
	if err := New(srv.URL).Insert(waittest.Context(t), []string{"host", "container"}, goldenRecords()); err != nil {
		t.Fatal(err)
	}
	req := waittest.Recv(t, "the insert request", requests)
	if req.err != nil {
		t.Fatal(req.err)
	}
	if req.method != http.MethodPost || req.path != "/insert/jsonline" || req.contentType != "application/x-ndjson" ||
		req.query != "_msg_field=_msg&_stream_fields=host%2Ccontainer&_time_field=_time" {
		t.Errorf("request = %s %s?%s, %s", req.method, req.path, req.query, req.contentType)
	}

	path := filepath.Join("testdata", "insert.golden")
	if os.Getenv("GOLDEN_UPDATE") == "1" {
		if err := os.MkdirAll("testdata", 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(req.body), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (GOLDEN_UPDATE=1 writes it)", err)
	}
	// The order of the lines counts, that of the keys within one does not.
	got, want := strings.Split(req.body, "\n"), strings.Split(string(raw), "\n")
	if len(got) != len(want) || got[len(got)-1] != "" {
		t.Fatalf("%d lines, want %d, each ended by a newline (GOLDEN_UPDATE=1 accepts it)", len(got)-1, len(want)-1)
	}
	for i := range got[:len(got)-1] {
		gotLine, gotSent := insertedLine(t, got[i])
		wantLine, wantSent := insertedLine(t, want[i])
		if !maps.Equal(gotLine, wantLine) {
			t.Errorf("%s:%d differs, GOLDEN_UPDATE=1 accepts it:\ngot  %.500s\nwant %.500s", path, i+1, got[i], want[i])
		} else if !maps.Equal(gotSent, wantSent) {
			t.Errorf("%s:%d is escaped differently, GOLDEN_UPDATE=1 accepts it:\ngot  %.500s\nwant %.500s", path, i+1, got[i], want[i])
		}
	}
}
