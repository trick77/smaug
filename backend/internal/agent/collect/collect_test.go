package collect

import (
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/trick77/smaug/internal/agentwire"
)

// socket serves h on a real unix socket in a short temp dir: socket paths are length-limited.
func socket(t *testing.T, h http.Handler) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "sa")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 30 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return sock
}

func TestListAndContainers(t *testing.T) {
	const list = `[{"Id":"w1","Names":["/web"],"Image":"nginx:1","State":"running","Labels":{"smaug.exclude":"True"}},
		{"Id":"x1","Names":[],"Image":"x","State":"running"},{"Id":"y1","Names":["/"],"Image":"y","State":"running"},
		{"Id":"j1","Names":["/job"],"Image":"job:1","State":"exited","Labels":{"smaug.exclude":"true"}},
		{"Id":"f1","Names":["/web/db","/flow"],"Image":"ghcr.io/trick77/flow:latest","State":"running",
		"Labels":{"smaug.exclude":"true","a":"b"},"Created":1798154351},
		{"Id":"p1","Names":["/paused"],"Image":"p","State":"paused"},
		{"Id":"r1","Names":["/loop"],"Image":"r","State":"restarting"},
		{"Id":"c1","Names":["/new"],"Image":"c","State":"created"},
		{"Id":"d1","Names":["/dead"],"Image":"d","State":"dead"}]`
	for _, kind := range []string{"docker", "podman"} {
		mux := http.NewServeMux()
		mux.HandleFunc("GET /containers/json", func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Query().Get("all") != "1" {
				http.Error(w, "all=1 missing", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(list))
		})
		if kind == "podman" {
			mux.HandleFunc("GET /libpod/_ping", func(http.ResponseWriter, *http.Request) {})
		}
		r := New(socket(t, mux))
		flow := agentwire.Container{Runtime: kind, Name: "flow", Image: "ghcr.io/trick77/flow:latest", ID: "f1",
			Excluded: true}
		job := agentwire.Container{Runtime: kind, Name: "job", Image: "job:1", ID: "j1", Excluded: true}
		web := agentwire.Container{Runtime: kind, Name: "web", Image: "nginx:1", ID: "w1"}
		paused := agentwire.Container{Runtime: kind, Name: "paused", Image: "p", ID: "p1"}
		loop := agentwire.Container{Runtime: kind, Name: "loop", Image: "r", ID: "r1"}
		all, err := r.List(t.Context())
		wantAll := []State{{Container: agentwire.Container{Runtime: kind, Name: "dead", Image: "d", ID: "d1"}},
			{Container: flow, Running: true, Created: time.Date(2026, 12, 24, 23, 19, 11, 0, time.UTC)}, {Container: job},
			{Container: loop, Running: true},
			{Container: agentwire.Container{Runtime: kind, Name: "new", Image: "c", ID: "c1"}},
			{Container: paused, Running: true}, {Container: web, Running: true}}
		if err != nil || !reflect.DeepEqual(all, wantAll) {
			t.Errorf("%s: List = %+v, %v, want %+v", kind, all, err, wantAll)
		}
		running, err := r.Containers(t.Context())
		if want := []agentwire.Container{flow, loop, paused, web}; err != nil || !reflect.DeepEqual(running, want) {
			t.Errorf("%s: Containers = %+v, %v, want %+v", kind, running, err, want)
		}
	}
}

func TestContainers_faultsNameTheSocket(t *testing.T) {
	answer := func(status int, body string) string {
		return socket(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}))
	}
	for name, tc := range map[string]struct{ sock, want string }{
		"missing":  {filepath.Join(t.TempDir(), "none.sock"), "dial unix"},
		"status":   {answer(http.StatusInternalServerError, ""), "status 500"},
		"not JSON": {answer(http.StatusOK, "<html>"), "decode"},
	} {
		_, err := New(tc.sock).Containers(t.Context())
		if err == nil || !strings.Contains(err.Error(), tc.sock) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want one naming %s and %q", name, err, tc.sock, tc.want)
		}
	}
}

func TestHostname(t *testing.T) {
	file := filepath.Join(t.TempDir(), "hostname")
	own, _ := os.Hostname()
	if got := Hostname(file); got != own {
		t.Errorf("missing file: %q, want %q", got, own)
	}
	for content, want := range map[string]string{"web-01\n": "web-01", " web-02 \nx\n": "web-02", "\n": own} {
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := Hostname(file); got != want {
			t.Errorf("%q: %q, want %q", content, got, want)
		}
	}
}
