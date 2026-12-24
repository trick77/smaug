package enroll

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/trick77/smaug/internal/store"
)

var now = time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)

func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "app.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func run(t *testing.T, st *store.Store, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := Run(t.Context(), st, args, &out, now)
	return out.String(), err
}

// mustRun runs a verb that prints a token and returns the token.
func mustRun(t *testing.T, st *store.Store, args ...string) string {
	t.Helper()
	out, err := run(t, st, args...)
	if err != nil {
		t.Fatalf("%q: %v", args, err)
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 2 || !tokenRE.MatchString(lines[0]) {
		t.Fatalf("output %q: want the token line and the shown-once line", out)
	}
	return lines[0]
}

func TestAdd(t *testing.T) {
	st := openStore(t)
	token := mustRun(t, st, "add", "web1")
	if h, ok, err := st.HostByToken(t.Context(), Hash(token)); err != nil || !ok || h.Name != "web1" {
		t.Errorf("HostByToken = %+v, %v, %v", h, ok, err)
	}
	if _, err := run(t, st, "add", "web1"); err == nil || !strings.Contains(err.Error(), "exists") {
		t.Errorf("second add = %v", err)
	}
	if _, err := run(t, st, "add", "Web_1"); err == nil || !strings.Contains(err.Error(), "invalid host name") {
		t.Errorf("add Web_1 = %v", err)
	}
}

func TestList(t *testing.T) {
	st := openStore(t)
	if out, err := run(t, st, "list"); err != nil || out != "no hosts\n" {
		t.Errorf("list of nothing = %q, %v", out, err)
	}
	token := mustRun(t, st, "add", "web1")
	mustRun(t, st, "add", "db.example.org")
	h, _, err := st.HostByToken(t.Context(), Hash(token))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.PutHello(t.Context(), h.ID, store.Hello{AgentVersion: "0.1\x1b\n.0",
		Containers: []store.Container{{Runtime: "docker", Name: "flow", Image: "flow:1"}}}, now); err != nil {
		t.Fatal(err)
	}
	out, err := run(t, st, "list")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	want := "NAME            LAST SEEN             CONTAINERS  AGENT\n" +
		"db.example.org  never                 0\n" +
		"web1            2026-12-24T10:00:00Z  1           0.1.0\n"
	if out != want {
		t.Errorf("list =\n%s\nwant\n%s", out, want)
	}
}

// A new token replaces the old one: a leaked token is revoked by reissuing.
func TestToken(t *testing.T) {
	st := openStore(t)
	old := mustRun(t, st, "add", "web1")
	fresh := mustRun(t, st, "token", "web1")
	if _, ok, err := st.HostByToken(t.Context(), Hash(old)); ok || err != nil {
		t.Errorf("old token still resolves: %v, %v", ok, err)
	}
	if h, ok, err := st.HostByToken(t.Context(), Hash(fresh)); err != nil || !ok || h.Name != "web1" {
		t.Errorf("new token: %+v, %v, %v", h, ok, err)
	}
}

func TestRemove(t *testing.T) {
	st := openStore(t)
	mustRun(t, st, "add", "web1")
	if out, err := run(t, st, "remove", "web1"); err != nil || out != "removed web1\n" {
		t.Errorf("remove = %q, %v", out, err)
	}
	for _, verb := range []string{"remove", "token"} {
		if _, err := run(t, st, verb, "web1"); err == nil || err.Error() != "no host web1" {
			t.Errorf("%s of a missing host = %v", verb, err)
		}
	}
}

func TestUsage(t *testing.T) {
	st := openStore(t)
	for _, args := range [][]string{nil, {"frob"}, {"add", "a", "b"}, {"list", "x"}} {
		if out, err := run(t, st, args...); err == nil || out != "" || !strings.Contains(err.Error(), "add <name>") {
			t.Errorf("%q = %q, %v", args, out, err)
		}
	}
}
