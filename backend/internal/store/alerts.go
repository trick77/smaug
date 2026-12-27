package store

import (
	"context"
	"time"
)

// StartAlerts returns the notifications' state; the first call ever makes it, with learningUntil.
func (s *Store) StartAlerts(ctx context.Context, learningUntil time.Time) (AlertState, error) {
	if _, err := s.db.ExecContext(ctx, `INSERT INTO alert_state (id, learning_until, reminded_at) VALUES (1, ?1, ?1)
		ON CONFLICT (id) DO NOTHING`, learningUntil.Unix()); err != nil {
		return AlertState{}, err
	}
	var until, reminded int64
	err := s.db.QueryRowContext(ctx, `SELECT learning_until, reminded_at FROM alert_state`).Scan(&until, &reminded)
	return AlertState{LearningUntil: time.Unix(until, 0).UTC(), RemindedAt: time.Unix(reminded, 0).UTC()}, err
}

// SetReminded records that a reminder was due at.
func (s *Store) SetReminded(ctx context.Context, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE alert_state SET reminded_at = ?`, at.Unix())
	return err
}

// PendingPatterns lists the warnings and errors to be announced, the oldest first.
func (s *Store) PendingPatterns(ctx context.Context) ([]Pattern, error) {
	return s.queryPatterns(ctx, `SELECT `+patternCols+` FROM pattern WHERE silent = 0 AND notified_at IS NULL AND
		muted_at IS NULL AND level IN ('warn', 'error') ORDER BY first_seen, id`)
}

// NotifiedPatterns lists the announced patterns that are not muted by id.
func (s *Store) NotifiedPatterns(ctx context.Context) ([]Pattern, error) {
	return s.queryPatterns(ctx, `SELECT `+patternCols+` FROM pattern WHERE notified_at IS NOT NULL AND muted_at IS NULL
		ORDER BY id`)
}

// SetPatternsNotified records that the patterns with these ids were announced at, all or none.
func (s *Store) SetPatternsNotified(ctx context.Context, ids []string, at time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	err = eachIDChunk(ids, `UPDATE pattern SET notified_at = ? WHERE id IN (?)`, func(query string, args []any) error {
		_, err := tx.ExecContext(ctx, query, append([]any{at.Unix()}, args...)...)
		return err
	})
	if err != nil {
		return err
	}
	return tx.Commit()
}

// SetSilentNotified records that the host's silence was announced at, or with nil that its return was. A host removed
// meanwhile is no error.
func (s *Store) SetSilentNotified(ctx context.Context, hostID int64, at *time.Time) error {
	var unix any
	if at != nil {
		unix = at.Unix()
	}
	_, err := s.db.ExecContext(ctx, `UPDATE host SET silent_notified_at = ? WHERE id = ?`, unix, hostID)
	return err
}
