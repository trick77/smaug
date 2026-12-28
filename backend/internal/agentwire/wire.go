// Package agentwire is the JSON documents an agent and the hub exchange.
package agentwire

import "time"

// Path is where an agent posts its Hello.
const Path = "/api/agent/v1/hello"

// Schema is the Hello version this package describes.
const Schema = 1

// Interval is the time between two hellos; StaleAfter is how long the hub waits before it calls a host silent. They
// live together so one cannot move without the other.
const (
	Interval   = time.Minute
	StaleAfter = 5 * time.Minute
)

// Limits the agent keeps and the hub enforces, in bytes and entries. A Hello within them fits MaxBody.
const (
	MaxBody       = 1 << 20
	MaxField      = 512
	MaxContainers = 500
	MaxErrors     = 16
)

// Hello says that an agent is alive and which containers it could read logs from. It carries no log lines,
// those travel in a Batch.
type Hello struct {
	Schema       int         `json:"schema"`
	AgentVersion string      `json:"agent_version"`
	Hostname     string      `json:"hostname"`         // display only, never identity
	Containers   []Container `json:"containers"`       // nil = no socket answered, the hub keeps what it has
	Errors       []string    `json:"errors,omitempty"` // collection faults, shown on the host
	// Journal says that the agent reads the host's journal: true once journalctl delivered a first entry.
	Journal bool `json:"journal,omitempty"`
}

// Container is one running container.
type Container struct {
	Runtime  string `json:"runtime"` // docker | podman
	Name     string `json:"name"`
	Image    string `json:"image"`
	ID       string `json:"id,omitempty"`       // the runtime's container id
	Excluded bool   `json:"excluded,omitempty"` // label smaug.exclude=true: its lines are not collected
	Error    string `json:"error,omitempty"`    // why its log could not be read, "" when it can
}
