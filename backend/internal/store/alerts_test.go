package store

import (
	"database/sql"
	"path/filepath"
	"slices"
	"testing"
	"testing/fstest"
	"time"

	"github.com/trick77/ship/kit/migrate"
	"github.com/trick77/ship/kit/sqlitex"
)

// A hub that had patterns and hosts before the notifications came announces none of them.
func TestMigrateAlerts_existingRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	db, err := sql.Open("sqlite3", sqlitex.DSN(path))
	if err != nil {
		t.Fatal(err)
	}
	const first = "0001_init.sql"
	script, err := migrationsFS.ReadFile("migrations/" + first)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrate.Up(t.Context(), db, fstest.MapFS{first: {Data: script}}, migrate.Options{Dialect: migrate.SQLite}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO pattern (id, app, level, template, raw, first_seen)
		VALUES ('a', 'flow', 'error', 't', 0, 1);
		INSERT INTO host (name, token_hash, created_at, last_seen) VALUES ('web1', x'01', 1, 2)`); err != nil {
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
	if err != nil || len(ps) != 1 || !ps[0].Silent || ps[0].NotifiedAt != nil {
		t.Errorf("patterns = %+v, %v, want one silent", ps, err)
	}
	hosts, err := s.Hosts(t.Context())
	if err != nil || len(hosts) != 1 || hosts[0].SilentNotifiedAt != nil {
		t.Errorf("hosts = %+v, %v, want one not announced", hosts, err)
	}
}

func TestStartAlerts(t *testing.T) {
	s, later := open(t), now.Add(time.Hour)
	for _, until := range []time.Time{now, later} {
		if st, err := s.StartAlerts(t.Context(), until); err != nil || st != (AlertState{LearningUntil: now, RemindedAt: now}) {
			t.Errorf("StartAlerts(%v) = %+v, %v, want the first call's", until, st, err)
		}
	}
	if err := s.SetReminded(t.Context(), later); err != nil {
		t.Fatal(err)
	}
	if st, err := s.StartAlerts(t.Context(), now); err != nil || st != (AlertState{LearningUntil: now, RemindedAt: later}) {
		t.Errorf("state after SetReminded = %+v, %v", st, err)
	}
}

func TestPendingPatterns(t *testing.T) {
	s, ctx := open(t), t.Context()
	p := func(id, level string, age time.Duration, silent bool) Pattern {
		return Pattern{ID: id, App: "flow", Level: level, Template: id, FirstSeen: now.Add(-age), Silent: silent}
	}
	addPatterns(t, s, p("a", "error", 0, false), p("b", "error", time.Hour, false), p("c", "info", 0, false), p("d", "", 0, false),
		p("e", "error", 0, true), p("f", "error", 0, false), p("g", "error", time.Hour, false), p("w", "warn", 0, false))
	check := func(name string, list func() ([]Pattern, error), want ...string) {
		t.Helper()
		if ps, err := list(); err != nil || !slices.Equal(patternIDs(ps), want) {
			t.Errorf("%s = %q, %v, want %q", name, patternIDs(ps), err, want)
		}
	}
	pending := func() ([]Pattern, error) { return s.PendingPatterns(ctx) }
	notified := func() ([]Pattern, error) { return s.NotifiedPatterns(ctx) }
	check("pending", pending, "b", "g", "a", "f")

	setMuted(t, s, "f", true, now)
	check("pending after a mute", pending, "b", "g", "a")
	setMuted(t, s, "f", false, now)
	check("pending after the mute was taken off", pending, "b", "g", "a")

	// The warning as an older version announced it.
	if err := s.SetPatternsNotified(ctx, []string{"a", "b", "w"}, now); err != nil {
		t.Fatal(err)
	}
	check("pending after two were announced", pending, "g")
	check("notified", notified, "a", "b")
	setMuted(t, s, "a", true, now)
	check("notified after a mute", notified, "b")
	setMuted(t, s, "a", false, now)
	check("notified after the mute was taken off", notified, "a", "b")
	ps, err := s.NotifiedPatterns(ctx)
	if err != nil || ps[0].Silent || ps[0].NotifiedAt == nil || !ps[0].NotifiedAt.Equal(now) {
		t.Errorf("an announced pattern = %+v, %v", ps, err)
	}
}

func TestSetSilentNotified(t *testing.T) {
	s, ctx := open(t), t.Context()
	if err := s.AddHost(ctx, "web1", []byte("h1"), now); err != nil {
		t.Fatal(err)
	}
	for _, at := range []*time.Time{&now, nil} {
		h, _, err := s.HostByToken(ctx, []byte("h1"))
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SetSilentNotified(ctx, h.ID, at); err != nil {
			t.Fatal(err)
		}
		h, _, err = s.HostByToken(ctx, []byte("h1"))
		if err != nil || (h.SilentNotifiedAt == nil) != (at == nil) || at != nil && !h.SilentNotifiedAt.Equal(*at) {
			t.Errorf("SilentNotifiedAt = %v, %v, want %v", h.SilentNotifiedAt, err, at)
		}
	}
	if err := s.SetSilentNotified(ctx, 99, &now); err != nil {
		t.Errorf("SetSilentNotified of a removed host = %v", err)
	}
}
