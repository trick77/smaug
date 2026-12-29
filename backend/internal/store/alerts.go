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

// announcedLevel is the condition for a pattern the notifications speak of: warnings are for the Overview only.
const announcedLevel = `level = 'error'`

// PendingPatterns lists the new errors to be announced, the oldest first: those never announced, and those that came
// back since. Of the latter the silent ones too: who calls a problem done wants to hear of it again.
func (s *Store) PendingPatterns(ctx context.Context) ([]Pattern, error) {
	return s.queryPatterns(ctx, `SELECT `+patternCols+` FROM pattern WHERE `+newProblem+` AND `+announcedLevel+` AND
		((returned_at IS NULL AND silent = 0 AND notified_at IS NULL) OR
		(returned_at IS NOT NULL AND coalesce(notified_at, 0) < returned_at))
		ORDER BY coalesce(returned_at, first_seen), id`)
}

// NotifiedPatterns lists the announced errors that are neither ignored nor done by id. Warnings announced by an older
// version are left out, and the members of a group: it stands for them.
func (s *Store) NotifiedPatterns(ctx context.Context) ([]Pattern, error) {
	return s.queryPatterns(ctx, `SELECT `+patternCols+` FROM pattern WHERE notified_at IS NOT NULL AND muted_at IS NULL
		AND merged_into IS NULL AND `+announcedLevel+` AND (done_at IS NULL OR returned_at IS NOT NULL) ORDER BY id`)
}

// SetPatternsNotified records that the patterns with these ids were announced at, all or none.
func (s *Store) SetPatternsNotified(ctx context.Context, ids []string, at time.Time) error {
	return s.stampPatterns(ctx, `UPDATE pattern SET notified_at = ? WHERE id IN (?)`, ids, at)
}

// SetSilentNotified records that the host's silence was announced at, or with nil that its return was. A host removed
// meanwhile is no error.
func (s *Store) SetSilentNotified(ctx context.Context, hostID int64, at *time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE host SET silent_notified_at = ? WHERE id = ?`, unixOf(at), hostID)
	return err
}
