package collect

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/trick77/ship/kit/waittest"
)

// testdata/events.jsonl is a container's start and die as Docker 29.10 sent them, recorded with
// `curl --unix-socket … -G --data-urlencode 'filters={"type":["container"],"event":["start","die","destroy"]}' /events`
// during a `docker run -d busybox:1.37 sleep 5`. Destroy and the older daemons' form are written by hand.
func TestEvents(t *testing.T) {
	recorded, err := os.ReadFile("testdata/events.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	const more = `{"Type":"container","Action":"destroy","Actor":{"ID":"a"}}{"status":"start","id":"b"}
		{"Type":"container","Action":"exec_die","Actor":{"ID":"c"}}
		{"Type":"network","Action":"destroy","Actor":{"ID":"d"}}
		{"Type":"container","Action":"start"}`
	requests := make(chan string, 1)
	r := New(socket(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		requests <- req.URL.Path + " " + req.URL.Query().Get("since") + " " + req.URL.Query().Get("filters")
		_, _ = w.Write(append(recorded, more...))
	})))
	var got []Event
	err = r.Events(waittest.Context(t), time.Unix(1798151476, 5), func(e Event) { got = append(got, e) })
	if !errors.Is(err, io.EOF) || !strings.Contains(err.Error(), r.socket) {
		t.Errorf("the stream ended: err = %v, want EOF naming %s", err, r.socket)
	}
	const id = "ff9345b5776da67840f7cc36fa65e838df49b0aefe2b21f41a84fcc3ebae8216"
	if want := []Event{{"start", id}, {"die", id}, {"destroy", "a"}, {"start", "b"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("events %v, want %v", got, want)
	}
	const filters = `{"type":["container"],"event":["start","die","destroy"]}`
	if q := waittest.Recv(t, "the events request", requests); q != "/events 1798151476.000000005 "+filters {
		t.Errorf("request %s", q)
	}
	_ = r.Events(waittest.Context(t), time.Time{}, func(Event) {})
	if q := waittest.Recv(t, "the events request", requests); q != "/events  "+filters {
		t.Errorf("request for new events only %s", q)
	}
}

func TestEvents_ctxEnds(t *testing.T) {
	r := New(socket(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _ = w.Write([]byte(`{"Type":"container","Action":"start","Actor":{"ID":"a"}}` + "\n"))
		_ = http.NewResponseController(w).Flush()
		<-req.Context().Done()
	})))
	ctx, cancel := context.WithCancel(waittest.Context(t))
	events, done := make(chan Event, 1), make(chan error, 1)
	go func() { done <- r.Events(ctx, time.Time{}, func(e Event) { events <- e }) }()
	if e := waittest.Recv(t, "an event while the stream is open", events); e != (Event{"start", "a"}) {
		t.Errorf("event %v", e)
	}
	cancel()
	if err := waittest.Recv(t, "the end of Events", done); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want ctx's", err)
	}
}

func TestEvents_faults(t *testing.T) {
	for name, tc := range map[string]struct {
		h    http.HandlerFunc
		want string
	}{
		"status": {func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"busy"}`))
		}, "status 500: busy"},
		"not JSON": {func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>")) }, "invalid character"},
		"connection lost": {func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"Type":`))
			_ = http.NewResponseController(w).Flush()
			panic(http.ErrAbortHandler)
		}, "unexpected EOF"},
	} {
		r := New(socket(t, tc.h))
		err := r.Events(waittest.Context(t), time.Time{}, func(e Event) { t.Errorf("%s: event %v", name, e) })
		if err == nil || !strings.Contains(err.Error(), r.socket) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want one naming the socket and %q", name, err, tc.want)
		}
	}
}
