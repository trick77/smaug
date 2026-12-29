package store

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// PatternState is what the owner made of a pattern.
type PatternState string

// The states. A new one waits for the owner's decision; one that was done and came back is new again.
const (
	StateNew     PatternState = "new"
	StateKnown   PatternState = "known"
	StateDone    PatternState = "done"
	StateIgnored PatternState = "ignored" // muted
)

// State is the pattern's state.
func (p Pattern) State() PatternState {
	switch {
	case p.MutedAt != nil:
		return StateIgnored
	case p.DoneAt != nil && p.ReturnedAt == nil:
		return StateDone
	case p.KnownAt != nil:
		return StateKnown
	default:
		return StateNew
	}
}

// Problem reports whether the pattern is one of warnings or errors, or was done and came back: only these are counted as
// new problems. Of them only the errors are announced.
func (p Pattern) Problem() bool {
	return p.Level == "warn" || p.Level == "error" || p.ReturnedAt != nil
}

// newProblem is the condition for a State of StateNew and Problem, of one that is no member of a group.
const newProblem = `merged_into IS NULL AND muted_at IS NULL AND known_at IS NULL AND
	(returned_at IS NOT NULL OR (done_at IS NULL AND level IN ('warn', 'error')))`

// NewProblems lists the problems that wait for a decision, errors first, then the latest.
func (s *Store) NewProblems(ctx context.Context) ([]Pattern, error) {
	return s.queryPatterns(ctx, `SELECT `+patternCols+` FROM pattern WHERE `+newProblem+`
		ORDER BY level != 'error', coalesce(returned_at, first_seen) DESC, id`)
}

// CountNewProblems is how many NewProblems lists.
func (s *Store) CountNewProblems(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM pattern WHERE `+newProblem).Scan(&n)
	return n, err
}

// SetPatternState puts a pattern into a state at now; ErrNoPattern when it is unknown or a member of a group,
// ErrTooManyMuted when MaxMutedPatterns others are ignored. Setting the state it has keeps that one's first time. One ignored before it was
// announced is silent from then on: taken back later, it is no news. An error known before it was announced counts as
// announced: the owner has seen it, and the daily reminder names it as any other.
func (s *Store) SetPatternState(ctx context.Context, id string, state PatternState, now time.Time) error {
	switch state {
	case StateNew:
		res, err := s.db.ExecContext(ctx, `UPDATE pattern SET muted_at = NULL, known_at = NULL, done_at = NULL,
			returned_at = NULL WHERE id = ? AND merged_into IS NULL`, id)
		return oneRow(res, err, ErrNoPattern)
	case StateKnown:
		res, err := s.db.ExecContext(ctx, `UPDATE pattern SET muted_at = NULL, known_at = coalesce(known_at, ?1),
			done_at = NULL, returned_at = NULL,
			notified_at = iif(silent = 0 AND `+announcedLevel+`, coalesce(notified_at, ?1), notified_at)
			WHERE id = ?2 AND merged_into IS NULL`, now.Unix(), id)
		return oneRow(res, err, ErrNoPattern)
	case StateDone:
		res, err := s.db.ExecContext(ctx, `UPDATE pattern SET muted_at = NULL, known_at = NULL,
			done_at = iif(done_at IS NOT NULL AND returned_at IS NULL, done_at, ?), returned_at = NULL
			WHERE id = ? AND merged_into IS NULL`, now.Unix(), id)
		return oneRow(res, err, ErrNoPattern)
	case StateIgnored:
		return s.mutePattern(ctx, id, now)
	default:
		return fmt.Errorf("unknown pattern state %q", state)
	}
}

// RestoreReturned makes a pattern again one that was done at done and came back at returned: what a decision about it
// taken back needs, else it would read as never done. ErrNoPattern when it is unknown or a member of a group.
func (s *Store) RestoreReturned(ctx context.Context, id string, done, returned time.Time) error {
	res, err := s.db.ExecContext(ctx, `UPDATE pattern SET muted_at = NULL, known_at = NULL, done_at = ?,
		returned_at = ? WHERE id = ? AND merged_into IS NULL`, done.Unix(), returned.Unix(), id)
	return oneRow(res, err, ErrNoPattern)
}

func (s *Store) mutePattern(ctx context.Context, id string, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// Write first, as in PutCursors. One statement counts and mutes: concurrent mutes cannot pass the limit.
	res, err := tx.ExecContext(ctx, `UPDATE pattern SET muted_at = coalesce(muted_at, ?), known_at = NULL,
		done_at = NULL, returned_at = NULL, silent = iif(notified_at IS NULL, 1, silent) WHERE id = ? AND
		merged_into IS NULL AND
		(muted_at IS NOT NULL OR (SELECT count(*) FROM pattern WHERE muted_at IS NOT NULL AND merged_into IS NULL) < ?)`,
		now.Unix(), id, MaxMutedPatterns)
	err = oneRow(res, err, ErrTooManyMuted)
	if errors.Is(err, ErrTooManyMuted) {
		var known bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pattern WHERE id = ? AND merged_into IS NULL)`, id).
			Scan(&known); err != nil {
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

// SetPatternsReturned records that the done ones among these patterns were logged again at, all or none.
func (s *Store) SetPatternsReturned(ctx context.Context, ids []string, at time.Time) error {
	return s.stampPatterns(ctx, `UPDATE pattern SET returned_at = ? WHERE id IN (?) AND done_at IS NOT NULL AND
		returned_at IS NULL AND muted_at IS NULL`, ids, at)
}

// stampPatterns runs an update that takes a time and then "id IN (?)", for all ids or none.
func (s *Store) stampPatterns(ctx context.Context, update string, ids []string, at time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	err = eachIDChunk(ids, update, func(query string, args []any) error {
		_, err := tx.ExecContext(ctx, query, append([]any{at.Unix()}, args...)...)
		return err
	})
	if err != nil {
		return err
	}
	return tx.Commit()
}

// unixOf is a time as its column has it, nil as NULL.
func unixOf(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.Unix()
}
