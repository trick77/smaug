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

// LogCursor is how far the hub has stored one stream of one container's log.
//
// Table: log_cursor
type LogCursor struct {
	HostID      int64
	ContainerID string
	Stream      string // stdout | stderr
	// TS is the runtime's timestamp of the last stored line, exact to the nanosecond.
	TS time.Time
	// N is that line's running number among the stream's lines with exactly that timestamp.
	N int
	// UpdatedAt is when the cursor last moved.
	UpdatedAt time.Time
}
