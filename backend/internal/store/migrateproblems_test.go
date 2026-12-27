package store

import (
	"database/sql"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/trick77/ship/kit/migrate"
	"github.com/trick77/ship/kit/sqlitex"
)

// What a hub had logged before there were problems is known, not new; what it muted stays ignored, and what it had yet
// to announce stays new.
func TestMigrateProblems_existingRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	db, err := sql.Open("sqlite3", sqlitex.DSN(path))
	if err != nil {
		t.Fatal(err)
	}
	before := fstest.MapFS{}
	for _, name := range []string{"0001_init.sql", "0002_alerts.sql", "0003_stat_sample.sql"} {
		script, err := migrationsFS.ReadFile("migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		before[name] = &fstest.MapFile{Data: script}
	}
	if _, err := migrate.Up(t.Context(), db, before, migrate.Options{Dialect: migrate.SQLite}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO pattern (id, app, level, template, raw, first_seen, silent, notified_at, muted_at)
		VALUES ('announced', 'flow', 'error', 't', 0, 1, 0, 2, NULL),
			('silent', 'flow', 'warn', 't', 0, 1, 1, NULL, NULL),
			('pending', 'flow', 'error', 't', 0, 1, 0, NULL, NULL),
			('info', 'flow', 'info', 't', 0, 1, 0, NULL, NULL),
			('nolevel', 'flow', '', 't', 1, 1, 0, NULL, NULL),
			('muted', 'flow', 'error', 't', 0, 1, 0, NULL, 3)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	s, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	ps, err := s.AllPatterns(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]PatternState{"announced": StateKnown, "silent": StateKnown, "pending": StateNew, "info": StateKnown,
		"nolevel": StateKnown, "muted": StateIgnored}
	if len(ps) != len(want) {
		t.Errorf("%d patterns, want %d", len(ps), len(want))
	}
	for _, p := range ps {
		if p.State() != want[p.ID] {
			t.Errorf("%s is %s, want %s", p.ID, p.State(), want[p.ID])
		}
	}
}
