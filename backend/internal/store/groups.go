package store

import (
	"context"
	"errors"
	"time"
)

// MaxGroupsPerApp is how many groups one app may have: each line of the app is held against them.
const MaxGroupsPerApp = 50

var (
	// ErrNoGroup is returned when there is no group of that id.
	ErrNoGroup = errors.New("no such group")
	// ErrTooManyGroups is returned when the app already has MaxGroupsPerApp groups.
	ErrTooManyGroups = errors.New("too many groups")
)

// Grouping is a group to be made.
type Grouping struct {
	ID       string
	Template string // the rule
	// From is the pattern whose decision the group takes over.
	From string
	// FirstSeen is the earliest of the members'.
	FirstSeen time.Time
	// LastLineAt is the latest of the members'.
	LastLineAt time.Time
	// Members are all patterns that end up in the group, From, the groups it absorbs and their members among them.
	Members []string
}

// GroupPatterns makes a group at now and returns its row. A pattern with the group's id becomes the group and keeps what
// was decided about it, only its last line moves up to the members'. The members keep all of theirs, for UngroupPattern. A
// new row counts as announced when a member was: the daily reminder goes on. ErrNoPattern when From is unknown or a
// member; ErrTooManyGroups and ErrTooManyMuted when the group would be one too many. With dryRun the answer is the same
// and nothing is written.
func (s *Store) GroupPatterns(ctx context.Context, g Grouping, now time.Time, dryRun bool) (Pattern, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Pattern{}, err
	}
	defer func() { _ = tx.Rollback() }()
	// Silent: who made the group needs no message about it.
	res, err := tx.ExecContext(ctx, `INSERT INTO pattern (id, app, level, template, raw, first_seen, last_line_at, silent,
		muted_at, notified_at, known_at, done_at, returned_at, grouped_at, group_made)
		SELECT ?1, app, level, ?2, raw, ?3, ?6, 1, muted_at, notified_at, known_at, done_at, returned_at, ?4, 1
		FROM pattern WHERE id = ?5 AND merged_into IS NULL
		ON CONFLICT (id) DO UPDATE SET grouped_at = excluded.grouped_at, merged_into = NULL,
		last_line_at = max(last_line_at, excluded.last_line_at)`,
		g.ID, g.Template, g.FirstSeen.Unix(), now.Unix(), g.From, g.LastLineAt.Unix())
	if err := oneRow(res, err, ErrNoPattern); err != nil {
		return Pattern{}, err
	}
	err = eachIDChunk(g.Members, `UPDATE pattern SET grouped_at = NULL, merged_into = ? WHERE id IN (?)`,
		func(query string, args []any) error {
			_, err := tx.ExecContext(ctx, query, append([]any{g.ID}, args...)...)
			return err
		})
	if err != nil {
		return Pattern{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE pattern SET notified_at = (SELECT min(m.notified_at) FROM pattern m
		WHERE m.merged_into = ?1) WHERE id = ?1 AND group_made = 1 AND notified_at IS NULL`, g.ID); err != nil {
		return Pattern{}, err
	}
	ps, err := queryPatterns(ctx, tx, `SELECT `+patternCols+` FROM pattern WHERE id = ?`, g.ID)
	if err != nil {
		return Pattern{}, err
	}
	group := ps[0]
	// Counted now that the absorbed groups and the muted members are none any more.
	var groups, muted int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE grouped_at IS NOT NULL AND app = ?),
		count(*) FILTER (WHERE muted_at IS NOT NULL AND merged_into IS NULL) FROM pattern`, group.App).
		Scan(&groups, &muted); err != nil {
		return Pattern{}, err
	}
	if groups > MaxGroupsPerApp {
		return Pattern{}, ErrTooManyGroups
	}
	if group.MutedAt != nil && muted > MaxMutedPatterns {
		return Pattern{}, ErrTooManyMuted
	}
	if dryRun {
		return group, nil
	}
	return group, tx.Commit()
}

// UngroupPattern ends a group: its members are ordinary patterns again, each as it was decided before, and so is the
// group's own row if lines had made it. The rows that groupings made, this one's and those of the groups it absorbed, are
// deleted whatever was decided: nobody logged them. It returns the deleted ids, and ErrNoGroup when id is no group.
func (s *Store) UngroupPattern(ctx context.Context, id string) ([]string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `UPDATE pattern SET grouped_at = NULL WHERE id = ? AND grouped_at IS NOT NULL`, id)
	if err := oneRow(res, err, ErrNoGroup); err != nil {
		return nil, err
	}
	const made = ` FROM pattern WHERE group_made = 1 AND (id = ?1 OR merged_into = ?1)`
	ps, err := queryPatterns(ctx, tx, `SELECT `+patternCols+made+` ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE`+made, id); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE pattern SET merged_into = NULL WHERE merged_into = ?`, id); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	deleted := make([]string, len(ps))
	for i, p := range ps {
		deleted[i] = p.ID
	}
	return deleted, nil
}

// PatternsOf lists the patterns of an app with exactly this level and rawness by id, members of groups too.
func (s *Store) PatternsOf(ctx context.Context, app, level string, raw bool) ([]Pattern, error) {
	return s.queryPatterns(ctx, `SELECT `+patternCols+` FROM pattern WHERE app = ? AND level = ? AND raw = ?
		ORDER BY id`, app, level, raw)
}

// Groups lists all groups whatever was decided about them, by app and rule.
func (s *Store) Groups(ctx context.Context) ([]Pattern, error) {
	return s.queryPatterns(ctx, `SELECT `+patternCols+` FROM pattern WHERE grouped_at IS NOT NULL
		ORDER BY app, template, id`)
}

// GroupMembers lists the members of all groups, the latest first.
func (s *Store) GroupMembers(ctx context.Context) ([]Member, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, merged_into FROM pattern WHERE merged_into IS NOT NULL
		ORDER BY first_seen DESC, id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Member
	for rows.Next() {
		var m Member
		if err := rows.Scan(&m.ID, &m.GroupID); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
