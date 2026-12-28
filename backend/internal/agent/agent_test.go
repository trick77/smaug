package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/trick77/smaug/internal/agent/client"
	"github.com/trick77/smaug/internal/agent/collect"
	"github.com/trick77/smaug/internal/agent/config"
	"github.com/trick77/smaug/internal/agentwire"
)

// docker serves containers of these names on a unix socket in a short temp dir: socket paths are length-limited.
func docker(t *testing.T, names ...string) *collect.Runtime {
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
	list := make([]map[string]any, 0, len(names))
	for _, n := range names {
		list = append(list, map[string]any{"Names": []string{"/" + n}, "Image": "img", "State": "running",
			"Id": "id-" + n})
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /containers/json", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(list)
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 30 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return collect.New(sock)
}

func TestCollect(t *testing.T) {
	missing := collect.New(filepath.Join(t.TempDir(), "none.sock"))
	collectFrom := func(rts ...*collect.Runtime) agentwire.Hello {
		return Collect(t.Context(), config.Config{HostnameFile: "/nonexistent"}, rts, "1.0.0", nil)
	}
	hello := collectFrom(docker(t, "flow"), missing)
	if hello.Schema != agentwire.Schema || hello.AgentVersion != "1.0.0" || len(hello.Containers) != 1 ||
		hello.Containers[0].Name != "flow" || len(hello.Errors) != 1 || !strings.Contains(hello.Errors[0], "none.sock") {
		t.Errorf("one of two sockets down: %+v", hello)
	}
	// nil keeps the hub's list, an empty one clears it.
	if hello := collectFrom(missing); hello.Containers != nil {
		t.Errorf("no socket answered: containers = %+v, want nil", hello.Containers)
	}
	if hello := collectFrom(docker(t)); hello.Containers == nil || len(hello.Containers) != 0 || hello.Errors != nil {
		t.Errorf("nothing runs: %+v, want an empty list", hello)
	}
}

func TestCollect_status(t *testing.T) {
	long := strings.Repeat("é", agentwire.MaxField)
	hello := Collect(t.Context(), config.Config{}, []*collect.Runtime{docker(t, "a", "b")}, "v",
		func() (map[string]string, []string) {
			return map[string]string{"id-b": long, "id-gone": "x"}, []string{"1 batches refused"}
		})
	if len(hello.Containers) != 2 || hello.Containers[0].Error != "" ||
		hello.Containers[1].Error != long[:agentwire.MaxField] {
		t.Errorf("containers %+v, want the error on b, cut", hello.Containers)
	}
	if len(hello.Errors) != 1 || hello.Errors[0] != "1 batches refused" {
		t.Errorf("errors %q", hello.Errors)
	}
}

func TestCollect_journal(t *testing.T) {
	reads := func(is bool) func() bool { return func() bool { return is } }
	for name, tc := range map[string]struct {
		journal []func() bool
		want    bool
	}{
		"off":     {nil, false},
		"nil":     {[]func() bool{nil}, false},
		"not yet": {[]func() bool{reads(false)}, false},
		"reads":   {[]func() bool{reads(true)}, true},
	} {
		if hello := Collect(t.Context(), config.Config{}, nil, "v", nil, tc.journal...); hello.Journal != tc.want {
			t.Errorf("%s: Journal = %t", name, hello.Journal)
		}
	}
}

func TestCollect_keepsTheHubsLimits(t *testing.T) {
	names := []string{strings.Repeat("x", agentwire.MaxField+1)}
	for i := range agentwire.MaxContainers + 1 {
		names = append(names, fmt.Sprintf("c%03d", i))
	}
	rts := []*collect.Runtime{docker(t, names...)}
	for range agentwire.MaxErrors + 1 {
		rts = append(rts, collect.New(filepath.Join(t.TempDir(), strings.Repeat("é", agentwire.MaxField))))
	}
	hello := Collect(t.Context(), config.Config{}, rts, "v", func() (map[string]string, []string) {
		return nil, []string{"refused " + strings.Repeat("x", agentwire.MaxField)}
	})
	if len(hello.Containers) != agentwire.MaxContainers || len(hello.Errors) != agentwire.MaxErrors {
		t.Fatalf("%d containers, %d errors", len(hello.Containers), len(hello.Errors))
	}
	if notes := hello.Errors[len(hello.Errors)-2:]; !strings.HasPrefix(notes[0], "refused ") ||
		!strings.HasPrefix(notes[1], "2 containers left out") {
		t.Errorf("last errors = %q, want the notes", notes)
	}
	for _, e := range hello.Errors {
		if len(e) > agentwire.MaxField {
			t.Errorf("an error of %d bytes", len(e))
		}
	}
}

func TestRun_backsOffAndRecovers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		fault := errors.New("down")
		results := []error{client.ErrUnauthorized, fault, fault, fault, fault, fault, nil, fault, nil, nil}
		var at []time.Time
		var logs bytes.Buffer
		Run(ctx, func(context.Context, agentwire.Hello) error {
			at = append(at, time.Now())
			if len(at) == len(results) {
				cancel()
			}
			return results[len(at)-1]
		}, func(context.Context) agentwire.Hello { return agentwire.Hello{} }, slog.New(slog.NewTextHandler(&logs, nil)))

		if len(at) != len(results) {
			t.Fatalf("%d posts, want %d", len(at), len(results))
		}
		// 0: a regular interval with its jitter.
		for i, want := range []time.Duration{5 * time.Second, 10 * time.Second, 20 * time.Second, 40 * time.Second,
			time.Minute, time.Minute, 0, 5 * time.Second, 0} {
			got := at[i+1].Sub(at[i])
			if want == 0 && (got < agentwire.Interval*9/10 || got > agentwire.Interval*11/10) || want != 0 && got != want {
				t.Errorf("wait %d = %s, want %s", i, got, want)
			}
		}
		if n := strings.Count(logs.String(), "accepted the hello"); n != 2 {
			t.Errorf("%d recoveries logged, want 2:\n%s", n, logs.String())
		}
		if !strings.Contains(logs.String(), "AGENT_TOKEN") {
			t.Error("the rejected token is not named")
		}
	})
}
