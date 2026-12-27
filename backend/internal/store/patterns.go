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

const patternCols = `id, app, level, template, raw, first_seen, muted_at, silent, notified_at`

// AddPatterns stores the patterns not known yet, all or none, unmuted and not announced: MutedAt and NotifiedAt of ps
// are ignored. A known id keeps its row as it is.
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
			silent) VALUES (?, ?, ?, ?, ?, ?, ?)`, p.ID, p.App, p.Level, p.Template, p.Raw, p.FirstSeen.Unix(), p.Silent); err != nil {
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

// MutedPatterns lists the muted patterns by id.
func (s *Store) MutedPatterns(ctx context.Context) ([]Pattern, error) {
	return s.queryPatterns(ctx, `SELECT `+patternCols+` FROM pattern WHERE muted_at IS NOT NULL ORDER BY id`)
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
	err := s.db.QueryRowContext(ctx, `SELECT count(*), count(*) FILTER (WHERE level != ''), count(muted_at),
		count(*) FILTER (WHERE first_seen >= ?) FROM pattern`, now.Add(-24*time.Hour).Unix()).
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

// SetPatternMuted mutes a pattern at now or unmutes it; ErrNoPattern when it is unknown, ErrTooManyMuted when
// MaxMutedPatterns others are muted. Muting a muted one keeps its first time. One muted before it was announced is silent
// from then on: unmuted later, it is no news.
func (s *Store) SetPatternMuted(ctx context.Context, id string, muted bool, now time.Time) error {
	if !muted {
		res, err := s.db.ExecContext(ctx, `UPDATE pattern SET muted_at = NULL WHERE id = ?`, id)
		return oneRow(res, err, ErrNoPattern)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// Write first, as in PutCursors. One statement counts and mutes: concurrent mutes cannot pass the limit.
	res, err := tx.ExecContext(ctx, `UPDATE pattern SET muted_at = coalesce(muted_at, ?),
		silent = iif(notified_at IS NULL, 1, silent) WHERE id = ? AND
		(muted_at IS NOT NULL OR (SELECT count(*) FROM pattern WHERE muted_at IS NOT NULL) < ?)`,
		now.Unix(), id, MaxMutedPatterns)
	err = oneRow(res, err, ErrTooManyMuted)
	if errors.Is(err, ErrTooManyMuted) {
		var known bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pattern WHERE id = ?)`, id).Scan(&known); err != nil {
			return err
		}
		if !known {
			return ErrNoPattern
		}
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

// DeleteUnmutedPatterns deletes the patterns with these ids that are not muted, all or none, and returns the ids it
// deleted.
func (s *Store) DeleteUnmutedPatterns(ctx context.Context, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	var out []string
	err = eachIDChunk(ids, `DELETE FROM pattern WHERE id IN (?) AND muted_at IS NULL RETURNING id`,
		func(query string, args []any) error {
			rows, err := tx.QueryContext(ctx, query, args...)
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
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Pattern
	for rows.Next() {
		var (
			p         Pattern
			firstSeen int64
			muted     sql.NullInt64
			notified  sql.NullInt64
		)
		if err := rows.Scan(&p.ID, &p.App, &p.Level, &p.Template, &p.Raw, &firstSeen, &muted, &p.Silent,
			&notified); err != nil {
			return nil, err
		}
		p.FirstSeen, p.MutedAt, p.NotifiedAt = time.Unix(firstSeen, 0).UTC(), unixOrNil(muted), unixOrNil(notified)
		out = append(out, p)
	}
	return out, rows.Err()
}
