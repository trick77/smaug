package httpapi

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/trick77/ship/kit/httpx"

	"github.com/trick77/smaug/internal/agentwire"
	"github.com/trick77/smaug/internal/enroll"
	"github.com/trick77/smaug/internal/store"
)

// unauthorized answers 401 the same way for a missing, a malformed and an unknown token.
func unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	httpx.WriteError(w, http.StatusUnauthorized, "unauthorized")
}

// postHello takes an agent's hello. The host is the one its token belongs to; the body is read only after that.
// Neither the token nor its hash is ever logged.
func (a *api) postHello(w http.ResponseWriter, r *http.Request) {
	token, ok := httpx.Bearer(r)
	if !ok {
		unauthorized(w)
		return
	}
	h, found, err := a.d.Store.HostByToken(r.Context(), enroll.Hash(token))
	if err != nil {
		failed(w, r, err)
		return
	}
	if !found {
		unauthorized(w)
		return
	}
	var hello agentwire.Hello
	if !httpx.DecodeJSON(w, r, &hello, agentwire.MaxBody) {
		return
	}
	if msg := invalid(hello); msg != "" {
		httpx.WriteError(w, http.StatusBadRequest, msg)
		return
	}
	err = a.d.Store.PutHello(r.Context(), h.ID, toStore(hello), a.d.Now())
	if errors.Is(err, store.ErrNoHost) {
		unauthorized(w) // removed since the token was looked up
		return
	}
	if err != nil {
		failed(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// invalid says what is wrong with a hello, "" when nothing is.
func invalid(h agentwire.Hello) string {
	if h.Schema != agentwire.Schema {
		return fmt.Sprintf("schema %d is not supported, want %d", h.Schema, agentwire.Schema)
	}
	if len(h.Containers) > agentwire.MaxContainers {
		return fmt.Sprintf("more than %d containers", agentwire.MaxContainers)
	}
	if len(h.Errors) > agentwire.MaxErrors {
		return fmt.Sprintf("more than %d errors", agentwire.MaxErrors)
	}
	fields := append([]string{h.AgentVersion, h.Hostname}, h.Errors...)
	for _, c := range h.Containers {
		if c.Name == "" {
			return "a container has no name"
		}
		fields = append(fields, c.Runtime, c.Name, c.Image)
	}
	for _, f := range fields {
		if len(f) > agentwire.MaxField {
			return fmt.Sprintf("a field is longer than %d bytes", agentwire.MaxField)
		}
	}
	return ""
}

func toStore(h agentwire.Hello) store.Hello {
	out := store.Hello{AgentVersion: h.AgentVersion, ReportedName: h.Hostname, CollectError: strings.Join(h.Errors, "\n")}
	if h.Containers == nil {
		return out
	}
	out.Containers = make([]store.Container, 0, len(h.Containers))
	for _, c := range h.Containers {
		out.Containers = append(out.Containers, store.Container(c))
	}
	return out
}

// Host states: never said hello, heard within agentwire.StaleAfter, silent for longer.
const (
	stateNever = "never"
	stateOK    = "ok"
	stateStale = "stale"
)

// hostRow is one host as GET /api/v1/hosts lists it.
type hostRow struct {
	Name         string            `json:"name"`
	ReportedName string            `json:"reportedName"`
	State        string            `json:"state"`
	LastSeen     *time.Time        `json:"lastSeen"`
	AgentVersion string            `json:"agentVersion"`
	Containers   []store.Container `json:"containers"`
	Error        string            `json:"error"`
}

func (a *api) hosts(w http.ResponseWriter, r *http.Request) {
	hosts, err := a.d.Store.Hosts(r.Context())
	if err != nil {
		failed(w, r, err)
		return
	}
	now := a.d.Now()
	rows := make([]hostRow, 0, len(hosts))
	for _, h := range hosts {
		rows = append(rows, hostRow{Name: h.Name, ReportedName: h.ReportedName, State: state(h, now),
			LastSeen: h.LastSeen, AgentVersion: h.AgentVersion, Containers: h.Containers, Error: h.CollectError})
	}
	httpx.WriteJSON(w, http.StatusOK, map[string][]hostRow{"hosts": rows})
}

func state(h store.Host, now time.Time) string {
	switch {
	case h.LastSeen == nil:
		return stateNever
	case now.Sub(*h.LastSeen) > agentwire.StaleAfter:
		return stateStale
	default:
		return stateOK
	}
}
