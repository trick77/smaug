package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/ncruces/go-sqlite3"
)

// cursorChunk is how many container ids go into one query, far below SQLite's 32766 variables. A log batch fits in one.
const cursorChunk = 500

// Cursors lists a host's log cursors by container id, then stream.
func (s *Store) Cursors(ctx context.Context, hostID int64) ([]LogCursor, error) {
	return s.cursors(ctx, `SELECT host_id, container_id, stream, ts, n, updated_at FROM log_cursor
		WHERE host_id = ? ORDER BY container_id, stream`, hostID)
}

// CursorsOf is Cursors for these containers only.
func (s *Store) CursorsOf(ctx context.Context, hostID int64, containerIDs []string) ([]LogCursor, error) {
	// Sorted, so the chunks follow each other in Cursors' order.
	ids := slices.Compact(slices.Sorted(slices.Values(containerIDs)))
	var out []LogCursor
	for chunk := range slices.Chunk(ids, cursorChunk) {
		args := []any{hostID}
		for _, id := range chunk {
			args = append(args, id)
		}
		cs, err := s.cursors(ctx, `SELECT host_id, container_id, stream, ts, n, updated_at FROM log_cursor
			WHERE host_id = ? AND container_id IN (?`+strings.Repeat(", ?", len(chunk)-1)+`)
			ORDER BY container_id, stream`, args...)
		if err != nil {
			return nil, err
		}
		out = append(out, cs...)
	}
	return out, nil
}

// cursors runs a query for whole log_cursor rows.
func (s *Store) cursors(ctx context.Context, query string, args ...any) ([]LogCursor, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []LogCursor
	for rows.Next() {
		var (
			c           LogCursor
			ts, updated int64
		)
		if err := rows.Scan(&c.HostID, &c.ContainerID, &c.Stream, &ts, &c.N, &updated); err != nil {
			return nil, err
		}
		c.TS, c.UpdatedAt = time.Unix(0, ts).UTC(), time.Unix(updated, 0).UTC()
		out = append(out, c)
	}
	return out, rows.Err()
}

// PutCursors moves a host's cursors to cs, all or none; ErrNoHost when the host was removed meanwhile. A cursor only
// moves forward: one at or past the given position stays as it is. HostID and UpdatedAt of cs are ignored.
func (s *Store) PutCursors(ctx context.Context, hostID int64, cs []LogCursor, now time.Time) error {
	if len(cs) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// No SELECT for the host first: a deferred transaction that starts by reading can fail its first write with
	// SQLITE_BUSY, past the busy timeout. The foreign key answers instead.
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO log_cursor (host_id, container_id, stream, ts, n, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (host_id, container_id, stream) DO UPDATE
		SET ts = excluded.ts, n = excluded.n, updated_at = excluded.updated_at
		WHERE (excluded.ts, excluded.n) > (log_cursor.ts, log_cursor.n)`)
	if err != nil {
		return err
	}
	defer func() { _ = stmt.Close() }()
	for _, c := range cs {
		_, err := stmt.ExecContext(ctx, hostID, c.ContainerID, c.Stream, c.TS.UnixNano(), c.N, now.Unix())
		if errors.Is(err, sqlite3.CONSTRAINT_FOREIGNKEY) {
			return ErrNoHost
		}
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

// PruneCursors deletes the cursors last moved before the given time and returns how many.
func (s *Store) PruneCursors(ctx context.Context, before time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM log_cursor WHERE updated_at < ?`, before.Unix())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
