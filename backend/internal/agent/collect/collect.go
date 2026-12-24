// Package collect reads what runs on the host: the containers of Docker-compatible API sockets and the host's name.
package collect

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/trick77/smaug/internal/agentwire"
)

const (
	// apiBase is the unversioned Docker Engine API, served at the daemon's own version: a pinned version breaks on
	// newer daemons (Docker 29 refuses anything below 1.44). The host part is a placeholder, the transport dials the
	// socket.
	apiBase = "http://docker"
	// podmanPing answers 200 only on Podman's compat API.
	podmanPing = "http://docker/libpod/_ping"
	// requestTimeout bounds one call to the socket.
	requestTimeout = 10 * time.Second
	// headerTimeout bounds the wait for the events stream's response headers: Docker 29.10 sends them at once, before
	// any event (measured).
	headerTimeout = 30 * time.Second
	// maxBody caps a response body read from the socket.
	maxBody = 32 << 20
	// maxHostname caps the hostname file bytes read; a hostname is at most 253.
	maxHostname = 4 << 10
)

// Runtime talks to one Docker-compatible API socket (Docker, or Podman's compat API).
type Runtime struct {
	socket string
	hc     *http.Client // short calls, bounded as a whole
	events *http.Client // no total timeout, ctx ends the stream
	logs   *http.Client // no header timeout either, see New
}

// New builds the Runtime for socket. Its http.Clients live as long as the Runtime: a transport per call would leak a
// connection each time.
func New(socket string) *Runtime {
	var d net.Dialer
	transport := func(headerTimeout time.Duration) *http.Transport {
		return &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return d.DialContext(ctx, "unix", socket)
			},
			MaxIdleConns:          2,
			IdleConnTimeout:       30 * time.Second,
			ResponseHeaderTimeout: headerTimeout,
		}
	}
	return &Runtime{
		socket: socket,
		hc:     &http.Client{Transport: transport(0), Timeout: requestTimeout},
		events: &http.Client{Transport: transport(headerTimeout)},
		// Docker 29 sends a log's response headers only with its first line (measured, followed). A header timeout would
		// break off every container that is silent for that long, and a log so big that finding the first line takes
		// longer would be scanned again and again.
		logs: &http.Client{Transport: transport(0)},
	}
}

// State is one container, running or not.
type State struct {
	agentwire.Container           // Error stays ""
	Running             bool      // as Docker counts: paused and restarting too
	Created             time.Time // whole seconds; zero when the runtime does not say
}

// List returns every container, sorted by name; one without a name is left out, the hub refuses it. The error names
// the socket.
func (r *Runtime) List(ctx context.Context) ([]State, error) {
	var cs []struct {
		ID      string            `json:"Id"`
		Names   []string          `json:"Names"`
		Image   string            `json:"Image"`
		State   string            `json:"State"`
		Created int64             `json:"Created"` // unix seconds
		Labels  map[string]string `json:"Labels"`
	}
	if err := r.get(ctx, "/containers/json?all=1", &cs); err != nil {
		return nil, err
	}
	kind := r.kind(ctx)
	out := make([]State, 0, len(cs))
	for _, c := range cs {
		name := ownName(c.Names)
		if name == "" {
			continue
		}
		st := State{Container: agentwire.Container{Runtime: kind, Name: name, Image: c.Image, ID: c.ID,
			Excluded: c.Labels[agentwire.ExcludeLabel] == "true"}}
		switch c.State {
		case "running", "paused", "restarting":
			st.Running = true
		}
		if c.Created > 0 {
			st.Created = time.Unix(c.Created, 0).UTC()
		}
		out = append(out, st)
	}
	slices.SortStableFunc(out, func(a, b State) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// Containers is List without the containers that do not run.
func (r *Runtime) Containers(ctx context.Context) ([]agentwire.Container, error) {
	all, err := r.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]agentwire.Container, 0, len(all))
	for _, s := range all {
		if s.Running {
			out = append(out, s.Container)
		}
	}
	return out, nil
}

// ownName is the container's own name among names, "" without one. Docker also lists the aliases other containers link
// it by, as "/other/alias" and in any order.
func ownName(names []string) string {
	for _, n := range names {
		if n = strings.TrimPrefix(n, "/"); !strings.Contains(n, "/") {
			return n
		}
	}
	return ""
}

// kind is "podman" when the libpod ping answers 200, else "docker"; a ping fault reads as docker.
func (r *Runtime) kind(ctx context.Context) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, podmanPing, nil)
	if err != nil {
		return "docker"
	}
	resp, err := r.hc.Do(req)
	if err != nil {
		return "docker"
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode == http.StatusOK {
		return "podman"
	}
	return "docker"
}

// answerError is a runtime's answer other than 200.
type answerError struct {
	code int
	msg  string
}

func (e *answerError) Error() string { return e.msg }

// get decodes the JSON answer of a GET into v.
func (r *Runtime) get(ctx context.Context, path string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiBase+path, nil)
	if err != nil {
		return fmt.Errorf("socket %s: %w", r.socket, err)
	}
	resp, err := r.hc.Do(req)
	if err != nil {
		return fmt.Errorf("socket %s: %w", r.socket, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("socket %s: GET %s: %w", r.socket, path,
			&answerError{code: resp.StatusCode, msg: fmt.Sprintf("status %d", resp.StatusCode)})
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(v); err != nil {
		return fmt.Errorf("socket %s: GET %s: decode: %w", r.socket, path, err)
	}
	return nil
}

// Hostname is the first line of file (the host's /etc/hostname mounted into the container), trimmed. os.Hostname(),
// the container id inside a container, stands in when the file is missing or empty.
func Hostname(file string) string {
	if f, err := os.Open(file); err == nil { //nolint:gosec // G304: the path is the operator's configuration
		defer func() { _ = f.Close() }()
		b, _ := io.ReadAll(io.LimitReader(f, maxHostname))
		line, _, _ := strings.Cut(string(b), "\n")
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	h, _ := os.Hostname()
	return h
}
