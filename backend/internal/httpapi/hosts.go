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

// agentHost is the host the request's token belongs to; without one it answers and returns false. Neither the token
// nor its hash is ever logged. Every agent route goes through here, so here its requests are counted: only with a valid
// token, or any scanner would drive the figure.
func (a *api) agentHost(w http.ResponseWriter, r *http.Request) (store.Host, bool) {
	token, ok := httpx.Bearer(r)
	if !ok {
		unauthorized(w)
		return store.Host{}, false
	}
	h, found, err := a.d.Store.HostByToken(r.Context(), enroll.Hash(token))
	if err != nil {
		a.agentFailed(w, r, err)
		return store.Host{}, false
	}
	if !found {
		unauthorized(w)
		return store.Host{}, false
	}
	if a.d.Meter != nil {
		a.d.Meter.Requested()
	}
	return h, true
}

// postHello takes an agent's hello. The body is read only after the token is known.
func (a *api) postHello(w http.ResponseWriter, r *http.Request) {
	h, ok := a.agentHost(w, r)
	if !ok {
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
	now := a.d.Now()
	err := a.d.Store.PutHello(r.Context(), h.ID, toStore(hello), now)
	if err == nil && hello.Journal && h.JournalSince == nil {
		err = a.d.Store.SetJournalSince(r.Context(), h.ID, now)
	}
	if errors.Is(err, store.ErrNoHost) {
		unauthorized(w) // removed since the token was looked up
		return
	}
	if err != nil {
		a.agentFailed(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// agentFailed is failed for a database that did not take an agent's hello, or its token.
func (a *api) agentFailed(w http.ResponseWriter, r *http.Request, err error) {
	// Not when the agent hung up: one with a bad connection would keep every other host's silence unnoticed.
	if a.d.HelloFailed != nil && r.Context().Err() == nil {
		a.d.HelloFailed()
	}
	failed(w, r, err)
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
		fields = append(fields, c.Runtime, c.Name, c.Image, c.ID, c.Error)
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
	Name         string         `json:"name"`
	ReportedName string         `json:"reportedName"`
	State        string         `json:"state"`
	LastSeen     *time.Time     `json:"lastSeen"`
	AgentVersion string         `json:"agentVersion"`
	Containers   []containerRow `json:"containers"`
	Error        string         `json:"error"`
	// Intermittent says the host is not always on. State stays stale while it is off.
	Intermittent bool `json:"intermittent"`
}

// containerRow is one container of a hostRow.
type containerRow struct {
	Runtime  string `json:"runtime"`
	Name     string `json:"name"`
	Image    string `json:"image"`
	ID       string `json:"id"` // "" from an agent too old to send it
	Excluded bool   `json:"excluded"`
	Error    string `json:"error"`
	// LastLog is when the hub last stored a line of this container id, nil when never.
	LastLog *time.Time `json:"lastLog"`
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
		cursors, err := a.d.Store.Cursors(r.Context(), h.ID)
		if err != nil {
			failed(w, r, err)
			return
		}
		rows = append(rows, hostRow{Name: h.Name, ReportedName: h.ReportedName, State: state(h, now),
			LastSeen: h.LastSeen, AgentVersion: h.AgentVersion, Containers: containerRows(h.Containers, cursors),
			Error: h.CollectError, Intermittent: h.Intermittent})
	}
	httpx.WriteJSON(w, http.StatusOK, map[string][]hostRow{"hosts": rows})
}

// maxIntermittentBody is far above any body of putHostIntermittent.
const maxIntermittentBody = 1 << 10

// putHostIntermittent sets whether the host is one that is not always on.
func (a *api) putHostIntermittent(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Intermittent *bool `json:"intermittent"` // a pointer: {} must not take the mark away
	}
	if !httpx.DecodeJSONWith(w, r, &in, maxIntermittentBody, httpx.DecodeOptions{Strict: true}) {
		return
	}
	if in.Intermittent == nil {
		httpx.WriteError(w, http.StatusBadRequest, "intermittent must be true or false")
		return
	}
	err := a.d.Store.SetHostIntermittent(r.Context(), r.PathValue("name"), *in.Intermittent)
	switch {
	case errors.Is(err, store.ErrNoHost):
		httpx.WriteError(w, http.StatusNotFound, "no such host")
	case err != nil:
		failed(w, r, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// containerRows joins a host's containers with its log cursors. A container without an id matches none: no cursor has
// an empty id.
func containerRows(containers []store.Container, cursors []store.LogCursor) []containerRow {
	last := map[string]*time.Time{}
	for _, c := range cursors {
		if t := last[c.ContainerID]; t == nil || t.Before(c.UpdatedAt) {
			last[c.ContainerID] = &c.UpdatedAt
		}
	}
	rows := make([]containerRow, 0, len(containers))
	for _, c := range containers {
		rows = append(rows, containerRow{Runtime: c.Runtime, Name: c.Name, Image: c.Image, ID: c.ID,
			Excluded: c.Excluded, Error: c.Error, LastLog: last[c.ID]})
	}
	return rows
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
