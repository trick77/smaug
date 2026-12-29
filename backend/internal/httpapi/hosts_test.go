package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/trick77/smaug/internal/agentwire"
	"github.com/trick77/smaug/internal/enroll"
	"github.com/trick77/smaug/internal/logdb"
	"github.com/trick77/smaug/internal/store"
)

func (fx *fixture) hello(t *testing.T, token string, h agentwire.Hello) *httptest.ResponseRecorder {
	t.Helper()
	b, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	return fx.do(http.MethodPost, agentwire.Path, string(b), "Authorization", "Bearer "+token)
}

func validHello() agentwire.Hello {
	return agentwire.Hello{Schema: agentwire.Schema, AgentVersion: "0.1.0", Hostname: "web1.lan",
		Containers: []agentwire.Container{{Runtime: "docker", Name: "flow", Image: "flow:1"}},
		Errors:     []string{"socket /b.sock: down"}}
}

func TestHello_showsOnTheHost(t *testing.T) {
	fx := newFixture(t)
	row := func() hostRow {
		t.Helper()
		var got struct{ Hosts []hostRow }
		fx.admin(t, "/api/v1/hosts", &got)
		if len(got.Hosts) != 1 {
			t.Fatalf("hosts = %+v", got.Hosts)
		}
		return got.Hosts[0]
	}
	want := hostRow{Name: "web1", State: stateNever, Containers: []containerRow{}}
	if got := row(); !reflect.DeepEqual(got, want) {
		t.Errorf("before the first hello: %+v, want %+v", got, want)
	}
	if rec := fx.hello(t, hostToken, validHello()); rec.Code != http.StatusNoContent {
		t.Fatalf("hello = %d %s", rec.Code, rec.Body)
	}
	seen := fx.now
	want = hostRow{Name: "web1", ReportedName: "web1.lan", State: stateOK, LastSeen: &seen, AgentVersion: "0.1.0",
		Containers: []containerRow{{Runtime: "docker", Name: "flow", Image: "flow:1"}}, Error: "socket /b.sock: down"}
	if got := row(); !reflect.DeepEqual(got, want) {
		t.Errorf("after a hello: %+v, want %+v", got, want)
	}
	fx.now = fx.now.Add(agentwire.StaleAfter)
	if got := row().State; got != stateOK {
		t.Errorf("at the limit: %s, want ok", got)
	}
	fx.now = fx.now.Add(time.Second)
	if got := row().State; got != stateStale {
		t.Errorf("past the limit: %s, want stale", got)
	}
}

// host is web1's row.
func (fx *fixture) host(t *testing.T) store.Host {
	t.Helper()
	h, ok, err := fx.store.HostByToken(t.Context(), enroll.Hash(hostToken))
	if err != nil || !ok {
		t.Fatalf("HostByToken = %v, %v", ok, err)
	}
	return h
}

// The first hello from an agent that reads the journal sets the time, a later one does not move it.
func TestHello_journalSince(t *testing.T) {
	fx := newFixture(t)
	hello := func(journal bool) *time.Time {
		t.Helper()
		h := validHello()
		h.Journal = journal
		if rec := fx.hello(t, hostToken, h); rec.Code != http.StatusNoContent {
			t.Fatalf("hello = %d %s", rec.Code, rec.Body)
		}
		return fx.host(t).JournalSince
	}
	if got := hello(false); got != nil {
		t.Errorf("without the journal: since %v", got)
	}
	fx.now = fx.now.Add(time.Hour)
	first := fx.now
	for _, journal := range []bool{true, true, false} {
		if got := hello(journal); got == nil || !got.Equal(first) {
			t.Errorf("at %v: since %v, want %v", fx.now, got, first)
		}
		fx.now = fx.now.Add(time.Hour)
	}
}

// It is reported and answered as a hello the database refused, so the agent's next one sets the time.
func TestHello_journalSinceNotSaved(t *testing.T) {
	lost := 0
	fx, writable := refusingFixture(t, "UPDATE OF journal_since ON host", func(d *Deps) { d.HelloFailed = func() { lost++ } })
	h := validHello()
	h.Journal = true
	if rec := fx.hello(t, hostToken, h); rec.Code != http.StatusInternalServerError || lost != 1 {
		t.Errorf("not saved: hello = %d with %d reported, want 500 and 1", rec.Code, lost)
	}
	writable()
	if rec := fx.hello(t, hostToken, h); rec.Code != http.StatusNoContent || fx.host(t).JournalSince == nil {
		t.Errorf("saved: hello = %d, journal since %v", rec.Code, fx.host(t).JournalSince)
	}
}

func TestHosts_containers(t *testing.T) {
	var recs []logdb.Record
	fx := newFixture(t, keep(&recs))
	h := validHello()
	h.Containers = []agentwire.Container{
		{Runtime: "docker", Name: "flow", Image: "flow:1", ID: "c1"},
		{Runtime: "docker", Name: "netra", Image: "netra:1", ID: "c2", Excluded: true},
		{Runtime: "podman", Name: "trakk", Image: "trakk:1", ID: "c3", Error: "log driver none"},
		{Runtime: "docker", Name: "old", Image: "old:1"},
	}
	if rec := fx.hello(t, hostToken, h); rec.Code != http.StatusNoContent {
		t.Fatalf("hello = %d %s", rec.Code, rec.Body)
	}
	// stdout moves last, though stderr comes after it in the store: the newer of the two counts.
	wantResult(t, fx.post(hostToken, encode(t, batch(line(0, "stderr", "a")))), agentwire.BatchResult{Stored: 1})
	fx.now = fx.now.Add(time.Minute)
	last := fx.now
	wantResult(t, fx.post(hostToken, encode(t, batch(line(0, "stdout", "b")))), agentwire.BatchResult{Stored: 1})
	fx.now = fx.now.Add(time.Minute)
	wantResult(t, fx.post(hostToken, encode(t, batch(line(0, "stdout", "b")))), agentwire.BatchResult{Duplicate: 1})

	var got struct{ Hosts []hostRow }
	fx.admin(t, "/api/v1/hosts", &got)
	want := []containerRow{
		{Runtime: "docker", Name: "flow", Image: "flow:1", ID: "c1", LastLog: &last},
		{Runtime: "docker", Name: "netra", Image: "netra:1", ID: "c2", Excluded: true},
		{Runtime: "podman", Name: "trakk", Image: "trakk:1", ID: "c3", Error: "log driver none"},
		{Runtime: "docker", Name: "old", Image: "old:1"},
	}
	if len(got.Hosts) != 1 || !reflect.DeepEqual(got.Hosts[0].Containers, want) {
		t.Errorf("hosts = %+v, want containers %+v", got.Hosts, want)
	}
}

func (fx *fixture) putIntermittent(host, body string) int {
	return fx.do(http.MethodPut, "/api/v1/hosts/"+host+"/intermittent", body, "Authorization", "Bearer "+adminToken,
		"Content-Type", "application/json").Code
}

func TestHosts_intermittent(t *testing.T) {
	fx := newFixture(t)
	if rec := fx.hello(t, hostToken, validHello()); rec.Code != http.StatusNoContent {
		t.Fatalf("hello = %d %s", rec.Code, rec.Body)
	}
	fx.now = fx.now.Add(agentwire.StaleAfter + time.Second)
	want := func(when string, on bool) {
		t.Helper()
		var got struct{ Hosts []hostRow }
		fx.admin(t, "/api/v1/hosts", &got)
		if len(got.Hosts) != 1 || got.Hosts[0].Intermittent != on || got.Hosts[0].State != stateStale {
			t.Errorf("%s: hosts = %+v, want a stale one with intermittent %v", when, got.Hosts, on)
		}
	}
	want("at first", false)
	if code := fx.putIntermittent("web1", `{"intermittent":true}`); code != http.StatusNoContent {
		t.Errorf("set = %d, want 204", code)
	}
	want("set", true)
	for _, body := range []string{"", `{}`, `{"intermittent":null}`, `{"intermittent":false,"x":1}`} {
		if code := fx.putIntermittent("web1", body); code != http.StatusBadRequest {
			t.Errorf("%q = %d, want 400", body, code)
		}
	}
	if code := fx.putIntermittent("nope", `{"intermittent":false}`); code != http.StatusNotFound {
		t.Errorf("unknown host = %d, want 404", code)
	}
	want("after what was refused", true)
	if code := fx.putIntermittent("web1", `{"intermittent":false}`); code != http.StatusNoContent {
		t.Errorf("unset = %d, want 204", code)
	}
	want("unset", false)
}

// Only a host's own token opens the agent API, the admin token does not.
func TestHello_unauthorized(t *testing.T) {
	fx := newFixture(t)
	for _, token := range []string{"", "agt_other", adminToken} {
		if rec := fx.hello(t, token, validHello()); rec.Code != http.StatusUnauthorized {
			t.Errorf("token %q = %d, want 401", token, rec.Code)
		}
	}
	if err := fx.store.DeleteHost(t.Context(), "web1"); err != nil {
		t.Fatal(err)
	}
	if rec := fx.hello(t, hostToken, validHello()); rec.Code != http.StatusUnauthorized {
		t.Errorf("removed host = %d, want 401", rec.Code)
	}
}

func TestHello_refused(t *testing.T) {
	fx := newFixture(t)
	long := strings.Repeat("x", agentwire.MaxField+1)
	for _, tc := range []struct {
		want   string
		change func(*agentwire.Hello)
	}{
		{"schema 2", func(h *agentwire.Hello) { h.Schema = 2 }},
		{"more than 500", func(h *agentwire.Hello) { h.Containers = make([]agentwire.Container, 501) }},
		{"more than 16 errors", func(h *agentwire.Hello) { h.Errors = make([]string, 17) }},
		{"has no name", func(h *agentwire.Hello) { h.Containers[0].Name = "" }},
		{"longer than 512", func(h *agentwire.Hello) { h.Containers[0].Image = long }},
		{"longer than 512", func(h *agentwire.Hello) { h.Containers[0].ID = long }},
		{"longer than 512", func(h *agentwire.Hello) { h.Containers[0].Error = long }},
	} {
		h := validHello()
		tc.change(&h)
		if rec := fx.hello(t, hostToken, h); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), tc.want) {
			t.Errorf("%s: %d %s", tc.want, rec.Code, rec.Body)
		}
	}
	if rec := fx.do(http.MethodPost, agentwire.Path, "{", "Authorization", "Bearer "+hostToken); rec.Code != http.StatusBadRequest {
		t.Errorf("not JSON = %d, want 400", rec.Code)
	}
}

// A hello the database loses is reported, one its agent gave up is not.
func TestHello_failed(t *testing.T) {
	lost := 0
	fx, writable := refusingFixture(t, "UPDATE ON host", func(d *Deps) { d.HelloFailed = func() { lost++ } })
	want := func(when string, code, n int) {
		t.Helper()
		if rec := fx.hello(t, hostToken, validHello()); rec.Code != code || lost != n {
			t.Errorf("%s: hello = %d with %d reported, want %d and %d", when, rec.Code, lost, code, n)
		}
	}
	want("not written", http.StatusInternalServerError, 1)
	writable()
	want("written", http.StatusNoContent, 1)
	_ = fx.store.Close()
	want("token not read", http.StatusInternalServerError, 2)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, agentwire.Path, strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer "+hostToken)
	if fx.h.ServeHTTP(httptest.NewRecorder(), req); lost != 2 {
		t.Error("the agent hung up: reported")
	}
}

func TestStoreFaultIs500(t *testing.T) {
	fx := newFixture(t)
	_ = fx.store.Close()
	if rec := fx.hello(t, hostToken, validHello()); rec.Code != http.StatusInternalServerError {
		t.Errorf("hello = %d, want 500", rec.Code)
	}
	rec := fx.do(http.MethodGet, "/api/v1/hosts", "", "Authorization", "Bearer "+adminToken)
	if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "sql") {
		t.Errorf("hosts = %d %s, want a bare 500", rec.Code, rec.Body)
	}
}
