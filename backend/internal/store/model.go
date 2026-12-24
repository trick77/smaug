package store

import "time"

// Host is an enrolled host with what its agent said last.
//
// Table: host
type Host struct {
	ID        int64
	Name      string
	TokenHash []byte
	CreatedAt time.Time
	// LastSeen is the last accepted hello, nil before the first one.
	LastSeen     *time.Time
	AgentVersion string
	// ReportedName is the hostname the agent reports: display only, never identity.
	ReportedName string
	Containers   []Container
	CollectError string
}
