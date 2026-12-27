// Package store is the hub's own state in SQLite (pure-Go ncruces driver, kit's DSN): what changes and must be
// joined. Log lines are append-only and live in VictoriaLogs (internal/logdb). The row types live in model.go;
// docs/schema.md describes them.
package store

import (
	"context"
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	_ "github.com/ncruces/go-sqlite3/driver" // registers "sqlite3", with the SQLite build it bundles
	"github.com/trick77/ship/kit/migrate"
	"github.com/trick77/ship/kit/sqlitex"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

// migrations is the embedded migrations directory, files at its root as kit's runner reads them.
func migrations() fs.FS {
	sub, err := fs.Sub(migrationsFS, "migrations")
	if err != nil {
		panic(err) // embedded at build time; a programmer error
	}
	return sub
}

// SchemaVersion is the number of the newest embedded migration, 0 when they cannot be listed. Open applies them all, so
// it is the version of every open database.
func SchemaVersion() int64 {
	ms, err := migrate.Files(migrations())
	if err != nil || len(ms) == 0 {
		return 0
	}
	return ms[len(ms)-1].Version
}

// Store is the hub's database.
type Store struct {
	db *sql.DB
}

// Open opens the database at path, creating its directory, migrated to the current schema.
func Open(ctx context.Context, path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite3", sqlitex.DSN(path))
	if err != nil {
		return nil, err
	}
	if _, err := migrate.Up(ctx, db, migrations(), migrate.Options{Dialect: migrate.SQLite}); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate %s: %w", path, err)
	}
	return &Store{db: db}, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// Ping reports whether the database answers.
func (s *Store) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }
