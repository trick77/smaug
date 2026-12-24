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

func TestContainers(t *testing.T) {
	const list = `[{"Names":["/web"],"Image":"nginx:1"},{"Names":[],"Image":"x"},{"Names":["/"],"Image":"y"},
		{"Names":["/web/db","/flow"],"Image":"ghcr.io/trick77/flow:latest"}]`
	for _, kind := range []string{"docker", "podman"} {
		mux := http.NewServeMux()
		mux.HandleFunc("GET /containers/json", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(list))
		})
		if kind == "podman" {
			mux.HandleFunc("GET /libpod/_ping", func(http.ResponseWriter, *http.Request) {})
		}
		got, err := New(socket(t, mux)).Containers(t.Context())
		want := []agentwire.Container{{Runtime: kind, Name: "flow", Image: "ghcr.io/trick77/flow:latest"},
			{Runtime: kind, Name: "web", Image: "nginx:1"}}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: Containers = %+v, %v, want %+v", kind, got, err, want)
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
