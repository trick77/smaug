package store

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

// lineTS has a nanosecond part no coarser unit or float holds.
var lineTS = time.Date(2026, 12, 24, 9, 59, 58, 123456789, time.UTC)

// addHost enrolls name and returns its id.
func addHost(t *testing.T, s *Store, name string) int64 {
	t.Helper()
	if err := s.AddHost(t.Context(), name, []byte(name), now); err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	h, ok, err := s.HostByToken(t.Context(), []byte(name))
	if err != nil || !ok {
		t.Fatalf("HostByToken = %v, %v", ok, err)
	}
	return h.ID
}

func putCursors(t *testing.T, s *Store, hostID int64, at time.Time, cs ...LogCursor) {
	t.Helper()
	if err := s.PutCursors(t.Context(), hostID, cs, at); err != nil {
		t.Fatalf("PutCursors: %v", err)
	}
}

func wantCursors(t *testing.T, s *Store, hostID int64, want ...LogCursor) {
	t.Helper()
	got, err := s.Cursors(t.Context(), hostID)
	if err != nil {
		t.Fatalf("Cursors: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Cursors(%d) = %+v, want %+v", hostID, got, want)
	}
}

func TestCursors_roundTripPerHost(t *testing.T) {
	s := open(t)
	web1, web2 := addHost(t, s, "web1"), addHost(t, s, "web2")
	wantCursors(t, s, web1)
	// HostID and UpdatedAt of the elements do not count.
	putCursors(t, s, web1, now, LogCursor{ContainerID: "b", TS: lineTS, N: 2},
		LogCursor{HostID: web2, ContainerID: "a", TS: lineTS.Add(1), UpdatedAt: now.Add(time.Hour)})
	putCursors(t, s, web2, now, LogCursor{ContainerID: "a", TS: lineTS.Add(5), N: 7})
	wantCursors(t, s, web1, LogCursor{HostID: web1, ContainerID: "a", TS: lineTS.Add(1), UpdatedAt: now},
		LogCursor{HostID: web1, ContainerID: "b", TS: lineTS, N: 2, UpdatedAt: now})
	wantCursors(t, s, web2, LogCursor{HostID: web2, ContainerID: "a", TS: lineTS.Add(5), N: 7, UpdatedAt: now})
}

func TestPutCursors_onlyForward(t *testing.T) {
	later := now.Add(time.Minute)
	for _, tc := range []struct {
		name  string
		ts    time.Time
		n     int
		moves bool
	}{
		{"older ts, higher n", lineTS.Add(-1), 9, false},
		{"same ts, lower n", lineTS, 2, false},
		{"same position", lineTS, 3, false},
		{"same ts, higher n", lineTS, 4, true},
		{"newer ts, lower n", lineTS.Add(1), 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := open(t)
			id := addHost(t, s, "web1")
			putCursors(t, s, id, now, LogCursor{ContainerID: "a", TS: lineTS, N: 3})
			putCursors(t, s, id, later, LogCursor{ContainerID: "a", TS: tc.ts, N: tc.n})
			want := LogCursor{HostID: id, ContainerID: "a", TS: lineTS, N: 3, UpdatedAt: now}
			if tc.moves {
				want.TS, want.N, want.UpdatedAt = tc.ts, tc.n, later
			}
			wantCursors(t, s, id, want)
		})
	}
}

func TestPutCursors_unknownHost(t *testing.T) {
	s := open(t)
	err := s.PutCursors(t.Context(), 42, []LogCursor{{ContainerID: "a", TS: lineTS}}, now)
	if !errors.Is(err, ErrNoHost) {
		t.Errorf("PutCursors = %v, want ErrNoHost", err)
	}
	wantCursors(t, s, 42)
	if err := s.PutCursors(t.Context(), 42, nil, now); err != nil {
		t.Errorf("PutCursors of nothing = %v", err)
	}
}

func TestPruneCursors(t *testing.T) {
	s := open(t)
	id := addHost(t, s, "web1")
	putCursors(t, s, id, now.Add(-time.Second), LogCursor{ContainerID: "old", TS: lineTS})
	putCursors(t, s, id, now, LogCursor{ContainerID: "kept", TS: lineTS})
	if n, err := s.PruneCursors(t.Context(), now); n != 1 || err != nil {
		t.Errorf("PruneCursors = %d, %v, want 1", n, err)
	}
	wantCursors(t, s, id, LogCursor{HostID: id, ContainerID: "kept", TS: lineTS, UpdatedAt: now})
}

// SQLite may hand a removed host's id to the next one, which must not inherit its cursors.
func TestDeleteHost_removesCursors(t *testing.T) {
	s := open(t)
	web1, web2 := addHost(t, s, "web1"), addHost(t, s, "web2")
	for _, id := range []int64{web1, web2} {
		putCursors(t, s, id, now, LogCursor{ContainerID: "a", TS: lineTS})
	}
	if err := s.DeleteHost(t.Context(), "web1"); err != nil {
		t.Fatalf("DeleteHost: %v", err)
	}
	wantCursors(t, s, web1)
	wantCursors(t, s, web2, LogCursor{HostID: web2, ContainerID: "a", TS: lineTS, UpdatedAt: now})
}
