package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/trick77/smaug/internal/agentwire"
)

const token = "agt_topsecret"

func TestPost_ok(t *testing.T) {
	var got agentwire.Hello
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != agentwire.Path {
			t.Errorf("request %s %s", r.Method, r.URL.Path)
		}
		if h := r.Header.Get("Authorization"); h != "Bearer "+token {
			t.Errorf("Authorization = %q", h)
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode: %v", err)
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()
	hello := agentwire.Hello{Schema: agentwire.Schema, AgentVersion: "1.2.3", Hostname: "h"}
	if err := New(srv.URL, token, "1.2.3", nil).Post(context.Background(), hello); err != nil {
		t.Fatalf("Post: %v", err)
	}
	if got.Hostname != "h" || got.Schema != agentwire.Schema {
		t.Errorf("server got %+v", got)
	}
}

func TestPost_statuses(t *testing.T) {
	for _, c := range []struct {
		code int
		want func(error) bool
	}{
		{http.StatusUnauthorized, func(err error) bool { return errors.Is(err, ErrUnauthorized) }},
		{http.StatusBadGateway, func(err error) bool {
			var se *StatusError
			return errors.As(err, &se) && se.Code == http.StatusBadGateway
		}},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(c.code) }))
		err := New(srv.URL, token, "v", nil).Post(context.Background(), agentwire.Hello{})
		srv.Close()
		if !c.want(err) {
			t.Errorf("status %d: err = %v", c.code, err)
		}
		if err != nil && strings.Contains(err.Error(), token) {
			t.Errorf("status %d: error holds the token", c.code)
		}
	}
}

func TestPostLogs(t *testing.T) {
	batch := agentwire.Batch{Schema: agentwire.LogsSchema, Containers: []agentwire.ContainerLines{{ID: "a", Name: "n",
		Lines: []agentwire.Line{{TS: time.Date(2026, 1, 2, 3, 4, 5, 6, time.UTC), Stream: "stdout", Text: "<x>"}}}}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != agentwire.LogsPath ||
			r.Header.Get("Authorization") != "Bearer "+token || r.Header.Get("User-Agent") != "smaug-agent/1.2.3" ||
			r.Header.Get("Content-Encoding") != "gzip" || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("request %s %s %v", r.Method, r.URL.Path, r.Header)
		}
		if got, err := agentwire.DecodeBatch(r.Body); err != nil || !reflect.DeepEqual(got, batch) {
			t.Errorf("batch %+v, %v", got, err)
		}
		_, _ = w.Write([]byte(`{"stored":1,"duplicate":2}`))
	}))
	defer srv.Close()
	body, err := agentwire.EncodeBatch(batch)
	if err != nil {
		t.Fatal(err)
	}
	res, err := New(srv.URL, token, "1.2.3", nil).PostLogs(t.Context(), body)
	if err != nil || res != (agentwire.BatchResult{Stored: 1, Duplicate: 2}) {
		t.Errorf("PostLogs = %+v, %v", res, err)
	}
}

func TestCursors(t *testing.T) {
	want := agentwire.Cursors{Containers: map[string]agentwire.StreamCursors{
		"a": {Stdout: agentwire.Cursor{TS: time.Date(2026, 1, 2, 3, 4, 5, 6, time.UTC), N: 7}}}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != agentwire.CursorsPath ||
			r.Header.Get("Authorization") != "Bearer "+token || r.ContentLength != 0 {
			t.Errorf("request %s %s %v", r.Method, r.URL.Path, r.Header)
		}
		_ = json.NewEncoder(w).Encode(want)
	}))
	defer srv.Close()
	if got, err := New(srv.URL, token, "v", nil).Cursors(t.Context()); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Cursors = %+v, %v, want %+v", got, err, want)
	}
}

func TestLogs_faults(t *testing.T) {
	for name, tc := range map[string]struct {
		code       int
		retryAfter string
		body       string
		want       StatusError // Code 0: another error
	}{
		"retry after":     {503, "5", "busy", StatusError{503, "busy", 5 * time.Second}},
		"no retry after":  {503, "", "busy", StatusError{503, "busy", 0}},
		"negative":        {503, "-5", "", StatusError{503, "", 0}},
		"a date":          {503, "Wed, 21 Oct 2026 07:28:00 GMT", "", StatusError{503, "", 0}},
		"beyond an int64": {503, "99999999999999999999", "", StatusError{503, "", 0}},
		"echoed token":    {400, "", "no " + token, StatusError{400, "no [token]", 0}},
		"a proxy's page":  {200, "", "<html>sign in</html>", StatusError{}},
		"answer cut off":  {200, "", `{"stored":`, StatusError{}},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tc.retryAfter != "" {
					w.Header().Set("Retry-After", tc.retryAfter)
				}
				w.WriteHeader(tc.code)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			c := New(srv.URL, token, "v", nil)
			_, postErr := c.PostLogs(t.Context(), []byte("a batch"))
			_, cursorsErr := c.Cursors(t.Context())
			for _, err := range []error{postErr, cursorsErr} {
				var se *StatusError
				if err == nil || errors.As(err, &se) != (tc.want.Code != 0) || se != nil && *se != tc.want {
					t.Errorf("err = %v (%+v), want %+v", err, se, tc.want)
				}
			}
		})
	}
}

// Logs may take longer than a hello, whose client must not wait that long.
func TestNew_timeouts(t *testing.T) {
	c := New("http://hub", token, "v", nil)
	if c.hello.Timeout != 30*time.Second || c.logs.Timeout != 60*time.Second {
		t.Errorf("timeouts %s and %s", c.hello.Timeout, c.logs.Timeout)
	}
}

// A 400's reason reaches the error, capped, and never with the token an echoing hub sends back.
func TestPost_statusBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "container name empty; auth "+r.Header.Get("Authorization")+"\n"+strings.Repeat("x", 1000),
			http.StatusBadRequest)
	}))
	defer srv.Close()
	err := New(srv.URL, token, "v", nil).Post(context.Background(), agentwire.Hello{})
	var se *StatusError
	if !errors.As(err, &se) || se.Code != http.StatusBadRequest {
		t.Fatalf("err = %v, want StatusError 400", err)
	}
	if !strings.HasPrefix(se.Body, "container name empty; auth Bearer [token] x") {
		t.Errorf("Body = %q", se.Body)
	}
	if len(se.Body) > 512 {
		t.Errorf("Body is %d bytes, want at most 512", len(se.Body))
	}
	if !strings.Contains(err.Error(), "container name empty") || strings.Contains(err.Error(), token) {
		t.Errorf("Error() = %q", err.Error())
	}
}

// A redirect is never followed: the token must not reach the other host.
func TestPost_noRedirect(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		t.Errorf("redirect followed, Authorization = %q", r.Header.Get("Authorization"))
	}))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+agentwire.Path, http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	err := New(srv.URL, token, "v", nil).Post(context.Background(), agentwire.Hello{})
	var se *StatusError
	if !errors.As(err, &se) || se.Code != http.StatusTemporaryRedirect {
		t.Errorf("err = %v, want StatusError 307", err)
	}
}

// A token echoed across the read limit, after enough whitespace that collapsing it would pull the piece under the
// cap, leaves no part of the token in the error.
func TestPost_statusBodyTokenAtReadLimit(t *testing.T) {
	readLimit := maxErrBody + len(token)
	for _, read := range []int{4, len(token) - 1} { // how much of the token falls inside the read limit
		prefix := "bad report:" + strings.Repeat(" ", readLimit-len("bad report:")-read)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(prefix + token + " trailing"))
		}))
		err := New(srv.URL, token, "v", nil).Post(context.Background(), agentwire.Hello{})
		srv.Close()
		var se *StatusError
		if !errors.As(err, &se) {
			t.Fatalf("read %d: err = %v, want StatusError", read, err)
		}
		if strings.Contains(err.Error(), token[:minTokenPiece]) || strings.Contains(se.Body, token[:8]) {
			t.Errorf("read %d: a token piece reached the error: %q", read, err.Error())
		}
		if se.Body != "bad report:" {
			t.Errorf("read %d: Body = %q", read, se.Body)
		}
	}
}
