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
	// SilentNotifiedAt is when the host's silence was announced, nil when it was not or the host is back.
	SilentNotifiedAt *time.Time
	// JournalSince is the hub's clock when the host's agent first reported reading the journal, or first sent a journal
	// line; nil when it never did.
	JournalSince *time.Time
	// Intermittent is set when the owner marked the host as not always on: its silence is expected, never announced.
	Intermittent bool
}

// APIToken is a read-only API token; the token itself is never stored, only its hash.
//
// Table: api_token
type APIToken struct {
	ID        int64
	Name      string
	TokenHash []byte
	// Prefix is the token's first characters.
	Prefix    string
	CreatedAt time.Time
	// ExpiresAt nil never expires.
	ExpiresAt *time.Time
	// LastUsedAt is the last admitted request, to the minute, nil before the first one.
	LastUsedAt *time.Time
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

// Pattern is what log lines have in common once their variables are masked.
//
// Table: pattern
type Pattern struct {
	// ID is 16 hex digits, a hash of App, Level, Template and Raw.
	ID  string
	App string
	// Level is empty for lines without one.
	Level    string
	Template string
	// Raw is set for a pattern of lines without the common log format.
	Raw bool
	// FirstSeen is the hub's clock when the first line arrived.
	FirstSeen time.Time
	// LastLineAt is the newest line's own time, never after the hub's clock at its arrival. It may lag by a minute, after
	// a crash by a day.
	LastLineAt time.Time
	// MutedAt is nil when the pattern is not muted.
	MutedAt *time.Time
	// Silent is set for a pattern that is never announced as new.
	Silent bool
	// NotifiedAt is when the pattern was announced, nil when it was not.
	NotifiedAt *time.Time
	// KnownAt is when the owner took note of it, or its first line when that was no news; nil when neither.
	KnownAt *time.Time
	// DoneAt is when the owner took it for fixed, nil when they did not. It stays when the pattern returns.
	DoneAt *time.Time
	// ReturnedAt is the hub's clock when it was logged again after DoneAt, nil when it was not.
	ReturnedAt *time.Time
	// GroupedAt is set for a group: its Template is the rule for the lines that get its ID.
	GroupedAt *time.Time
	// MergedInto is the ID of the group the pattern is a member of, "" without one. The group's state holds for it then,
	// its own waits for the group's end.
	MergedInto string
	// GroupMade is set for a row that a grouping made: it was no problem before and is none after the group's end.
	GroupMade bool
}

// Member is a pattern merged into a group.
//
// Table: pattern
type Member struct{ ID, GroupID string }

// AlertState is what the notifications know besides the patterns and hosts, the only row.
//
// Table: alert_state
type AlertState struct {
	// LearningUntil ends the time in which every new pattern is silent.
	LearningUntil time.Time
	// RemindedAt is when the last daily reminder was due, sent or not; at first LearningUntil.
	RemindedAt time.Time
}

// StatSample is what the hub measured about itself in one interval of internal/meter.
//
// Table: stat_sample
type StatSample struct {
	Time time.Time // the interval's start

	BatchesOK, BatchesRefused, Lines, Duplicates, ECS, Raw, Masked, NotifySent, NotifyFailed int64
	// Requests is every agent request with a host's token, whatever it was answered.
	Requests int64

	DelayCounts []int64 // per delay bucket, see internal/meter
	StoreBytes  *int64  // the log store's size on disk when the interval ended, nil when it was not read
}
