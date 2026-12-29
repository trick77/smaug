package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"
)

// MaxMutedPatterns is how many patterns can be muted at once: hiding them in a log search puts every muted id into one
// query, and the log store refuses a query above 16 KiB.
const MaxMutedPatterns = 300

var (
	// ErrNoPattern is returned when there is no pattern of that id.
	ErrNoPattern = errors.New("no such pattern")
	// ErrTooManyMuted is returned when MaxMutedPatterns other patterns are already muted.
	ErrTooManyMuted = errors.New("too many muted patterns")
)

// idChunk is how many ids one statement takes: SQLite limits the parameters of a statement.
const idChunk = 500

const patternCols = `id, app, level, template, raw, first_seen, last_line_at, muted_at, silent, notified_at, known_at,
	done_at, returned_at, grouped_at, merged_into, group_made`

// AddPatterns stores the patterns not known yet, all or none, neither muted, done, announced nor grouped: these fields of
// ps are ignored, KnownAt is not. A known id keeps its row as it is.
func (s *Store) AddPatterns(ctx context.Context, ps []Pattern) error {
	if len(ps) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, p := range ps {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO pattern (id, app, level, template, raw, first_seen,
			last_line_at, silent, known_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, p.ID, p.App, p.Level, p.Template, p.Raw,
			p.FirstSeen.Unix(), p.LastLineAt.Unix(), p.Silent, unixOf(p.KnownAt)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SetPatternsLastLine records when the patterns' newest lines were logged, all or none. A later time stays; a pattern
// deleted meanwhile is no error.
func (s *Store) SetPatternsLastLine(ctx context.Context, last map[string]time.Time) error {
	if len(last) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.PrepareContext(ctx, `UPDATE pattern SET last_line_at = max(last_line_at, ?) WHERE id = ?`)
	if err != nil {
		return err
	}
	defer func() { _ = stmt.Close() }()
	for id, at := range last {
		if _, err := stmt.ExecContext(ctx, at.Unix(), id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Patterns lists the patterns with these ids by id; unknown ids are left out.
func (s *Store) Patterns(ctx context.Context, ids []string) ([]Pattern, error) {
	var out []Pattern
	// The chunks come in id order, so the whole list does too.
	err := eachIDChunk(ids, `SELECT `+patternCols+` FROM pattern WHERE id IN (?) ORDER BY id`,
		func(query string, args []any) error {
			ps, err := s.queryPatterns(ctx, query, args...)
			out = append(out, ps...)
			return err
		})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// AllPatterns lists every pattern by id.
func (s *Store) AllPatterns(ctx context.Context) ([]Pattern, error) {
	return s.queryPatterns(ctx, `SELECT `+patternCols+` FROM pattern ORDER BY id`)
}

// MutedPatterns lists the muted patterns by id. For a member of a group only the group's state holds: it is left out.
func (s *Store) MutedPatterns(ctx context.Context) ([]Pattern, error) {
	return s.queryPatterns(ctx, `SELECT `+patternCols+` FROM pattern WHERE muted_at IS NOT NULL AND merged_into IS NULL
		ORDER BY id`)
}

// PatternsWithLinesSince lists the patterns whose newest line is not older than since by id. Members of groups are left
// out: a group's newest line is that of its members too.
func (s *Store) PatternsWithLinesSince(ctx context.Context, since time.Time) ([]Pattern, error) {
	return s.queryPatterns(ctx, `SELECT `+patternCols+` FROM pattern WHERE last_line_at >= ? AND merged_into IS NULL
		ORDER BY id`, since.Unix())
}

// PatternTotals counts the known patterns.
type PatternTotals struct {
	Total, WithLevel, Muted int
	// New24h counts the silent ones too: without a notification channel every pattern is silent.
	New24h int
}

// PatternTotals counts the patterns as they are at now.
func (s *Store) PatternTotals(ctx context.Context, now time.Time) (PatternTotals, error) {
	var total, withLevel, muted, new24h int
	err := s.db.QueryRowContext(ctx, `SELECT count(*), count(*) FILTER (WHERE level != ''),
		count(muted_at) FILTER (WHERE merged_into IS NULL), count(*) FILTER (WHERE first_seen >= ?) FROM pattern`, now.Add(-24*time.Hour).Unix()).
		Scan(&total, &withLevel, &muted, &new24h)
	if err != nil {
		return PatternTotals{}, err
	}
	return PatternTotals{Total: total, WithLevel: withLevel, Muted: muted, New24h: new24h}, nil
}

// NewPatternsHourly counts, for each of the hours since the whole hour (UTC) from lies in, the patterns first seen in it,
// silent or not.
func (s *Store) NewPatternsHourly(ctx context.Context, from time.Time, hours int) ([]int, error) {
	out := make([]int, max(hours, 0))
	start := from.UTC().Truncate(time.Hour)
	rows, err := s.db.QueryContext(ctx, `SELECT (first_seen - ?1) / 3600, count(*) FROM pattern
		WHERE first_seen >= ?1 AND first_seen < ?2 GROUP BY 1`,
		start.Unix(), start.Add(time.Duration(len(out))*time.Hour).Unix())
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var hour, n int
		if err := rows.Scan(&hour, &n); err != nil {
			return nil, err
		}
		out[hour] = n
	}
	return out, rows.Err()
}

// DeletePatterns deletes the patterns with these ids, all or none, and returns the ids it deleted. It leaves the muted
// ones, and the problems called done or known since decided: forgotten, they would be news when they are logged again.
// One born known, at its first line, was nobody's decision. A group stays as long as it has a member, a member goes
// whatever was decided about it: new lines of its kind are the group's.
func (s *Store) DeletePatterns(ctx context.Context, ids []string, decided time.Time) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	var out []string
	err = eachIDChunk(ids, `DELETE FROM pattern WHERE (merged_into IS NOT NULL OR (muted_at IS NULL
		AND NOT (done_at IS NOT NULL AND returned_at IS NULL AND done_at >= ?1)
		AND NOT (known_at IS NOT NULL AND known_at != first_seen AND level IN ('warn', 'error') AND known_at >= ?1)
		AND NOT (grouped_at IS NOT NULL AND EXISTS (SELECT 1 FROM pattern m WHERE m.merged_into = pattern.id))))
		AND id IN (?) RETURNING id`,
		func(query string, args []any) error {
			rows, err := tx.QueryContext(ctx, query, append([]any{decided.Unix()}, args...)...)
			if err != nil {
				return err
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var id string
				if err := rows.Scan(&id); err != nil {
					return err
				}
				out = append(out, id)
			}
			return rows.Err()
		})
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return out, nil
}

// eachIDChunk calls run for every idChunk of the sorted, distinct ids, with the "(?)" of query widened to the chunk.
func eachIDChunk(ids []string, query string, run func(query string, args []any) error) error {
	ids = slices.Compact(slices.Sorted(slices.Values(ids)))
	for chunk := range slices.Chunk(ids, idChunk) {
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		list := "(?" + strings.Repeat(", ?", len(chunk)-1) + ")"
		if err := run(strings.Replace(query, "(?)", list, 1), args); err != nil {
			return err
		}
	}
	return nil
}

// queryPatterns runs a query for patternCols.
func (s *Store) queryPatterns(ctx context.Context, query string, args ...any) ([]Pattern, error) {
	return queryPatterns(ctx, s.db, query, args...)
}

// queryPatterns is the method on db, the database or a transaction.
func queryPatterns(ctx context.Context, db interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}, query string, args ...any) ([]Pattern, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Pattern
	for rows.Next() {
		var (
			p         Pattern
			firstSeen int64
			lastLine  int64
			muted     sql.NullInt64
			notified  sql.NullInt64
			known     sql.NullInt64
			done      sql.NullInt64
			returned  sql.NullInt64
			grouped   sql.NullInt64
			merged    sql.NullString
		)
		if err := rows.Scan(&p.ID, &p.App, &p.Level, &p.Template, &p.Raw, &firstSeen, &lastLine, &muted,
			&p.Silent, &notified, &known, &done, &returned, &grouped, &merged, &p.GroupMade); err != nil {
			return nil, err
		}
		p.FirstSeen, p.LastLineAt = time.Unix(firstSeen, 0).UTC(), time.Unix(lastLine, 0).UTC()
		p.MutedAt, p.NotifiedAt = unixOrNil(muted), unixOrNil(notified)
		p.GroupedAt, p.MergedInto = unixOrNil(grouped), merged.String
		p.KnownAt, p.DoneAt, p.ReturnedAt = unixOrNil(known), unixOrNil(done), unixOrNil(returned)
		out = append(out, p)
	}
	return out, rows.Err()
}
