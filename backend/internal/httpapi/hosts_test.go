package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/trick77/smaug/internal/agentwire"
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
	want := hostRow{Name: "web1", State: stateNever, Containers: []store.Container{}}
	if got := row(); !reflect.DeepEqual(got, want) {
		t.Errorf("before the first hello: %+v, want %+v", got, want)
	}
	if rec := fx.hello(t, hostToken, validHello()); rec.Code != http.StatusNoContent {
		t.Fatalf("hello = %d %s", rec.Code, rec.Body)
	}
	seen := fx.now
	want = hostRow{Name: "web1", ReportedName: "web1.lan", State: stateOK, LastSeen: &seen, AgentVersion: "0.1.0",
		Containers: []store.Container{{Runtime: "docker", Name: "flow", Image: "flow:1"}}, Error: "socket /b.sock: down"}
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
	for want, change := range map[string]func(*agentwire.Hello){
		"schema 2":            func(h *agentwire.Hello) { h.Schema = 2 },
		"more than 500":       func(h *agentwire.Hello) { h.Containers = make([]agentwire.Container, 501) },
		"more than 16 errors": func(h *agentwire.Hello) { h.Errors = make([]string, 17) },
		"has no name":         func(h *agentwire.Hello) { h.Containers[0].Name = "" },
		"longer than 512":     func(h *agentwire.Hello) { h.Containers[0].Image = long },
	} {
		h := validHello()
		change(&h)
		if rec := fx.hello(t, hostToken, h); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%s: %d %s", want, rec.Code, rec.Body)
		}
	}
	if rec := fx.do(http.MethodPost, agentwire.Path, "{", "Authorization", "Bearer "+hostToken); rec.Code != http.StatusBadRequest {
		t.Errorf("not JSON = %d, want 400", rec.Code)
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
