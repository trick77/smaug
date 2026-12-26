package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// ErrNoAPIToken is returned when there is no API token of that id.
var ErrNoAPIToken = errors.New("no such api token")

// touchEvery is how old an API token's last use must be to be written again: a client polling the logs must not write
// on every request.
const touchEvery = time.Minute

const apiTokenCols = `id, name, token_hash, prefix, created_at, expires_at, last_used_at` //nolint:gosec // G101: column names

// scanAPIToken reads a row of apiTokenCols.
func scanAPIToken(row interface{ Scan(dest ...any) error }) (APIToken, error) {
	var (
		t             APIToken
		created       int64
		expires, used sql.NullInt64
	)
	if err := row.Scan(&t.ID, &t.Name, &t.TokenHash, &t.Prefix, &created, &expires, &used); err != nil {
		return APIToken{}, err
	}
	t.CreatedAt, t.ExpiresAt, t.LastUsedAt = time.Unix(created, 0).UTC(), unixOrNil(expires), unixOrNil(used)
	return t, nil
}

func unixOrNil(n sql.NullInt64) *time.Time {
	if !n.Valid {
		return nil
	}
	t := time.Unix(n.Int64, 0).UTC()
	return &t
}

// AddAPIToken stores t, its ID and LastUsedAt aside, and returns it as stored.
func (s *Store) AddAPIToken(ctx context.Context, t APIToken) (APIToken, error) {
	var expires any // NULL never expires
	if t.ExpiresAt != nil {
		expires = t.ExpiresAt.Unix()
	}
	return scanAPIToken(s.db.QueryRowContext(ctx, `INSERT INTO api_token (name, token_hash, prefix, created_at, expires_at)
		VALUES (?, ?, ?, ?, ?) RETURNING `+apiTokenCols, t.Name, t.TokenHash, t.Prefix, t.CreatedAt.Unix(), expires))
}

// APITokens lists every API token, newest first.
func (s *Store) APITokens(ctx context.Context) ([]APIToken, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+apiTokenCols+` FROM api_token ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []APIToken
	for rows.Next() {
		t, err := scanAPIToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// APITokenByHash is the API token with this hash, an expired one too; false when there is none.
func (s *Store) APITokenByHash(ctx context.Context, hash []byte) (APIToken, bool, error) {
	t, err := scanAPIToken(s.db.QueryRowContext(ctx, `SELECT `+apiTokenCols+` FROM api_token WHERE token_hash = ?`, hash))
	if errors.Is(err, sql.ErrNoRows) {
		return APIToken{}, false, nil
	}
	return t, err == nil, err
}

// TouchAPIToken records that t was used at now, at most once per touchEvery.
func (s *Store) TouchAPIToken(ctx context.Context, t APIToken, now time.Time) error {
	if t.LastUsedAt != nil && now.Sub(*t.LastUsedAt) < touchEvery {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `UPDATE api_token SET last_used_at = ? WHERE id = ?`, now.Unix(), t.ID)
	return err
}

// DeleteAPIToken revokes an API token; ErrNoAPIToken when there is none.
func (s *Store) DeleteAPIToken(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM api_token WHERE id = ?`, id)
	return oneRow(res, err, ErrNoAPIToken)
}
