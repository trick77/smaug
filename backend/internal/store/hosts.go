package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

var (
	// ErrHostExists is returned when a host of that name is already enrolled.
	ErrHostExists = errors.New("host exists")
	// ErrNoHost is returned when no host of that name or id is enrolled.
	ErrNoHost = errors.New("no such host")
)

// Container is one running container of a host, an element of host.containers.
type Container struct {
	Runtime string `json:"runtime"`
	Name    string `json:"name"`
	Image   string `json:"image"`
	ID      string `json:"id"`
	// Excluded is set when the agent does not read this container's log.
	Excluded bool `json:"excluded"`
	// Error is why the agent cannot read this container's log, empty when it can.
	Error string `json:"error"`
}

// Hello is one accepted agent hello.
type Hello struct {
	AgentVersion, ReportedName, CollectError string
	// Containers replaces the stored list; nil (no socket answered) keeps it.
	Containers []Container
}

const hostCols = `id, name, token_hash, created_at, last_seen, agent_version, reported_name, containers, collect_error,
	silent_notified_at, journal_since, intermittent`

// scanHost reads a row of hostCols.
func scanHost(row interface{ Scan(dest ...any) error }) (Host, error) {
	var (
		h          Host
		created    int64
		lastSeen   sql.NullInt64
		silent     sql.NullInt64
		journal    sql.NullInt64
		containers string
	)
	if err := row.Scan(&h.ID, &h.Name, &h.TokenHash, &created, &lastSeen, &h.AgentVersion, &h.ReportedName,
		&containers, &h.CollectError, &silent, &journal, &h.Intermittent); err != nil {
		return Host{}, err
	}
	h.CreatedAt, h.LastSeen, h.SilentNotifiedAt = time.Unix(created, 0).UTC(), unixOrNil(lastSeen), unixOrNil(silent)
	h.JournalSince = unixOrNil(journal)
	if err := json.Unmarshal([]byte(containers), &h.Containers); err != nil {
		return Host{}, fmt.Errorf("host %s: containers: %w", h.Name, err)
	}
	return h, nil
}

// AddHost enrolls a host under name with its agent token's hash; ErrHostExists when the name is taken.
func (s *Store) AddHost(ctx context.Context, name string, tokenHash []byte, now time.Time) error {
	res, err := s.db.ExecContext(ctx, `INSERT INTO host (name, token_hash, created_at) VALUES (?, ?, ?)
		ON CONFLICT (name) DO NOTHING`, name, tokenHash, now.Unix())
	return oneRow(res, err, ErrHostExists)
}

// SetHostToken replaces a host's token hash; ErrNoHost when the host is unknown.
func (s *Store) SetHostToken(ctx context.Context, name string, tokenHash []byte) error {
	res, err := s.db.ExecContext(ctx, `UPDATE host SET token_hash = ? WHERE name = ?`, tokenHash, name)
	return oneRow(res, err, ErrNoHost)
}

// SetHostIntermittent marks a host as not always on, or takes that back; ErrNoHost when the host is unknown. Marking it
// also forgets that its silence was announced, or its return would be.
func (s *Store) SetHostIntermittent(ctx context.Context, name string, on bool) error {
	res, err := s.db.ExecContext(ctx, `UPDATE host SET intermittent = ?1,
		silent_notified_at = CASE WHEN ?1 THEN NULL ELSE silent_notified_at END WHERE name = ?2`, on, name)
	return oneRow(res, err, ErrNoHost)
}

// DeleteHost removes a host and, by cascade, its log cursors; ErrNoHost when it is unknown. Its log lines stay until
// the log store's retention.
func (s *Store) DeleteHost(ctx context.Context, name string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM host WHERE name = ?`, name)
	return oneRow(res, err, ErrNoHost)
}

// PutHello stores what a host's agent said at now; ErrNoHost when the host was removed meanwhile.
func (s *Store) PutHello(ctx context.Context, hostID int64, h Hello, now time.Time) error {
	var containers any // NULL keeps the stored list
	if h.Containers != nil {
		b, err := json.Marshal(h.Containers)
		if err != nil {
			return err
		}
		containers = string(b)
	}
	res, err := s.db.ExecContext(ctx, `UPDATE host SET last_seen = ?, agent_version = ?, reported_name = ?,
		collect_error = ?, containers = coalesce(?, containers) WHERE id = ?`,
		now.Unix(), h.AgentVersion, h.ReportedName, h.CollectError, containers, hostID)
	return oneRow(res, err, ErrNoHost)
}

// SetJournalSince notes that the host's agent reads the journal, the first time only: a later call keeps the stored
// time. ErrNoHost when the host was removed meanwhile.
func (s *Store) SetJournalSince(ctx context.Context, hostID int64, now time.Time) error {
	res, err := s.db.ExecContext(ctx, `UPDATE host SET journal_since = coalesce(journal_since, ?) WHERE id = ?`,
		now.Unix(), hostID)
	return oneRow(res, err, ErrNoHost)
}

// Hosts lists every host by name.
func (s *Store) Hosts(ctx context.Context) ([]Host, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+hostCols+` FROM host ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Host
	for rows.Next() {
		h, err := scanHost(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// HostByToken is the host whose agent token has this hash; false when there is none.
func (s *Store) HostByToken(ctx context.Context, tokenHash []byte) (Host, bool, error) {
	h, err := scanHost(s.db.QueryRowContext(ctx, `SELECT `+hostCols+` FROM host WHERE token_hash = ?`, tokenHash))
	if errors.Is(err, sql.ErrNoRows) {
		return Host{}, false, nil
	}
	return h, err == nil, err
}

// oneRow is none when a statement that ran touched no row.
func oneRow(res sql.Result, err, none error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return none
	}
	return nil
}
