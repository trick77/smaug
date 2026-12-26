package logdb

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

var oneRecord = []Record{{Time: time.Unix(1, 0), Msg: "m"}}

func TestInsert(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodPost || r.URL.Path != "/insert/jsonline" {
			t.Errorf("request = %s %s, want POST /insert/jsonline", r.Method, r.URL.Path)
		}
		want := "_msg_field=_msg&_stream_fields=host%2Ccontainer&_time_field=_time"
		if r.URL.RawQuery != want {
			t.Errorf("query = %s, want %s", r.URL.RawQuery, want)
		}
		if ct := r.Header.Get("Content-Type"); ct != "application/x-ndjson" {
			t.Errorf("Content-Type = %q", ct)
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
		}
		const head = `{"_time":"2026-12-24T10:00:00.123456789Z","_msg":"a <b> & \"c\"\nd",`
		const second = `{"_time":"2026-12-24T10:00:00Z","_msg":"second"}` + "\n"
		got := string(body)
		if got != head+`"host":"h","log.level":"info"}`+"\n"+second && // the fields come in any order
			got != head+`"log.level":"info","host":"h"}`+"\n"+second {
			t.Errorf("body =\n%s", got)
		}
		if r.ContentLength != int64(len(body)) {
			t.Errorf("Content-Length = %d, want %d", r.ContentLength, len(body))
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	c := New(srv.URL)
	cet := time.FixedZone("CET", 3600)
	err := c.Insert(t.Context(), []string{"host", "container"}, []Record{
		{
			Time: time.Date(2026, 12, 24, 11, 0, 0, 123456789, cet), Msg: "a <b> & \"c\"\nd",
			Fields: map[string]string{"log.level": "info", "host": "h"},
		},
		{Time: time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC), Msg: "second"},
	})
	if err != nil {
		t.Errorf("Insert: %v", err)
	}
	if err := c.Insert(t.Context(), nil, nil); err != nil {
		t.Errorf("Insert of nothing: %v", err)
	}
	if calls != 1 {
		t.Errorf("%d requests, want 1: none for no records", calls)
	}
}

// encoded is s as a json.Encoder without HTML escaping writes it.
func encoded(t *testing.T, s string) string {
	t.Helper()
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		t.Fatal(err)
	}
	return strings.TrimSuffix(b.String(), "\n")
}

func quoteTexts() []string {
	texts := []string{
		"", "plain", "<a href='x'>&</a>", `"`, `\`, `\"`, "a\u2028b\u2029", "\u2027\u202a", "\ufffd", "\xff", "a\xffb\xfe", "é\xc3",
		"\xe2\x80", "\xe2\x80\xa8", "\xed\xa0\x80", "\xf0\x9f\x98\x80", "\xf4\x90\x80\x80", "\xc0\x80", "\n\n", "a\nb", "\u0080\u009f",
	}
	for c := range 256 {
		texts = append(texts, string([]byte{byte(c)}), string([]byte{'a', byte(c), 'b'}))
	}
	return texts
}

func TestAppendQuote(t *testing.T) {
	for _, s := range quoteTexts() {
		if got, want := string(appendQuote([]byte("x"), s)), "x"+encoded(t, s); got != want {
			t.Errorf("%q = %s, want %s", s, got, want)
		}
	}
}

func FuzzQuote(f *testing.F) {
	for _, s := range quoteTexts() {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if got, want := string(appendQuote(nil, s)), encoded(t, s); got != want {
			t.Errorf("%q = %s, want %s", s, got, want)
		}
	})
}

// A reader the transport has not closed yet keeps the buffer from the next insert.
func TestInsertBody_release(t *testing.T) {
	b := newInsertBody()
	b.buf = append(b.buf, "abc"...)
	first, second := b.reader(), b.reader()
	for i, r := range []io.ReadCloser{first, second} { // each reads all of it
		if got, err := io.ReadAll(r); err != nil || string(got) != "abc" {
			t.Errorf("reader %d: %q, %v", i, got, err)
		}
	}
	b.release()
	for range 2 { // the second Close counts for nothing
		if err := first.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if n := b.users.Load(); n != 1 {
		t.Errorf("%d users, want 1: the open reader", n)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
	if n := b.users.Load(); n != 0 {
		t.Errorf("%d users, want 0", n)
	}
}

// Inserts at once and answers before the body is read: no request carries another one's bytes (and -race sees a
// buffer used again too early).
func TestInsert_concurrent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("_stream_fields") == "early" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
		}
		lines := strings.SplitAfter(string(body), "\n")
		if len(lines) != 1001 {
			t.Errorf("%d lines, want 1000", len(lines)-1)
		}
		for _, l := range lines[:len(lines)-1] {
			if l != lines[0] {
				t.Errorf("a line of another insert: %.100s", l)
				return
			}
		}
	}))
	defer srv.Close()
	c := New(srv.URL)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			recs := slices.Repeat([]Record{{Time: time.Unix(1, 0), Msg: strings.Repeat(string(rune('a'+i)), 500+i)}}, 1000)
			for range 5 {
				if err := c.Insert(t.Context(), []string{"early"}, recs); err == nil {
					t.Error("a refused insert succeeded")
				}
				if err := c.Insert(t.Context(), []string{"host"}, recs); err != nil {
					t.Errorf("Insert: %v", err)
				}
			}
		})
	}
	wg.Wait()
}

func TestInsert_refused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, "disk full"+strings.Repeat("x", 2000))
	}))
	c := New(srv.URL)
	err := c.Insert(t.Context(), nil, oneRecord)
	if err == nil || !strings.Contains(err.Error(), "status 500: disk fullxxx") {
		t.Errorf("err = %v, want the status and the body's start", err)
	} else if n := strings.Count(err.Error(), "x"); n != 512-len("disk full") {
		t.Errorf("error holds %d filler bytes, want the body cut at 512", n)
	}
	srv.Close()
	if err := c.Insert(t.Context(), nil, oneRecord); err == nil {
		t.Error("Insert into a stopped server succeeded")
	}
	if err := New("http://bad host").Insert(t.Context(), nil, oneRecord); err == nil {
		t.Error("Insert to a malformed URL succeeded")
	}
}

func TestInsert_redirectIsNoSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/insert/jsonline" {
			http.Redirect(w, r, "/login", http.StatusFound)
		}
	}))
	defer srv.Close()
	if err := New(srv.URL).Insert(t.Context(), nil, oneRecord); err == nil {
		t.Error("Insert answered by a redirect succeeded")
	}
}

func TestInsert_cancel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		cancel() // the request has arrived, the answer never does
		<-release
	}))
	defer srv.Close()
	defer close(release)
	if err := New(srv.URL).Insert(ctx, nil, oneRecord); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

func TestPing(t *testing.T) {
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			t.Errorf("path = %s, want /health", r.URL.Path)
		}
		w.WriteHeader(status)
	}))
	c := New(srv.URL)
	if err := c.Ping(t.Context()); err != nil {
		t.Errorf("Ping of a healthy server: %v", err)
	}
	status = http.StatusServiceUnavailable
	if err := c.Ping(t.Context()); err == nil {
		t.Error("Ping of an unhealthy server succeeded")
	}
	srv.Close()
	if err := c.Ping(t.Context()); err == nil {
		t.Error("Ping of a stopped server succeeded")
	}
}

func TestPing_badURL(t *testing.T) {
	if err := New("http://bad host").Ping(t.Context()); err == nil {
		t.Error("Ping of a malformed URL succeeded")
	}
}
