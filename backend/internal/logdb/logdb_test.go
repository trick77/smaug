package logdb

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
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
		want = `{"_msg":"a <b> & \"c\"\nd","_time":"2026-12-24T10:00:00.123456789Z","host":"h","log.level":"info"}` + "\n" +
			`{"_msg":"second","_time":"2026-12-24T10:00:00Z"}` + "\n"
		if string(body) != want {
			t.Errorf("body =\n%swant\n%s", body, want)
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
