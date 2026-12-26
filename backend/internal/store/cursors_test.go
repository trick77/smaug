package store

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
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
	putCursors(t, s, web1, now, LogCursor{ContainerID: "b", Stream: "stdout", TS: lineTS, N: 2},
		LogCursor{HostID: web2, ContainerID: "a", Stream: "stdout", TS: lineTS.Add(1), UpdatedAt: now.Add(time.Hour)},
		LogCursor{ContainerID: "b", Stream: "stderr", TS: lineTS.Add(2)})
	putCursors(t, s, web2, now, LogCursor{ContainerID: "a", Stream: "stdout", TS: lineTS.Add(5), N: 7})
	wantCursors(t, s, web1,
		LogCursor{HostID: web1, ContainerID: "a", Stream: "stdout", TS: lineTS.Add(1), UpdatedAt: now},
		LogCursor{HostID: web1, ContainerID: "b", Stream: "stderr", TS: lineTS.Add(2), UpdatedAt: now},
		LogCursor{HostID: web1, ContainerID: "b", Stream: "stdout", TS: lineTS, N: 2, UpdatedAt: now})
	wantCursors(t, s, web2,
		LogCursor{HostID: web2, ContainerID: "a", Stream: "stdout", TS: lineTS.Add(5), N: 7, UpdatedAt: now})
}

func TestCursorsOf(t *testing.T) {
	s := open(t)
	web1, web2 := addHost(t, s, "web1"), addHost(t, s, "web2")
	var all []LogCursor // web1's, in Cursors' order
	var ids []string
	for i := range 2*cursorChunk + 1 {
		id := fmt.Sprintf("c%04d", i)
		ids = append(ids, id)
		for _, stream := range []string{"stderr", "stdout"} {
			all = append(all, LogCursor{HostID: web1, ContainerID: id, Stream: stream, TS: lineTS, N: i, UpdatedAt: now})
		}
	}
	putCursors(t, s, web1, now, all...)
	putCursors(t, s, web2, now, LogCursor{ContainerID: ids[1], Stream: "stdout", TS: lineTS.Add(5)},
		LogCursor{ContainerID: "web2's", Stream: "stdout", TS: lineTS})
	reversed := slices.Clone(ids)
	slices.Reverse(reversed)
	for name, tc := range map[string]struct {
		ids  []string
		want []LogCursor
	}{
		"nil":                  {nil, nil},
		"empty":                {[]string{}, nil},
		"unknown":              {[]string{"x", "web2's"}, nil},
		"both streams of one":  {ids[1:2], all[2:4]},
		"some, one unknown":    {[]string{ids[3], "x", ids[1]}, slices.Concat(all[2:4], all[6:8])},
		"duplicates":           {[]string{ids[1], ids[1], ids[1]}, all[2:4]},
		"several chunks":       {reversed, all},
		"duplicates in chunks": {slices.Concat(ids, reversed), all},
	} {
		asked := slices.Clone(tc.ids)
		got, err := s.CursorsOf(t.Context(), web1, tc.ids)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %d cursors %.300v, %v, want %d", name, len(got), got, err, len(tc.want))
		}
		if !slices.Equal(tc.ids, asked) {
			t.Errorf("%s: the caller's ids were reordered", name)
		}
	}
}

// A cursor that cannot be stored takes those before it back.
func TestPutCursors_allOrNone(t *testing.T) {
	s := open(t)
	id := addHost(t, s, "web1")
	err := s.PutCursors(t.Context(), id, []LogCursor{{ContainerID: "a", Stream: "stdout", TS: lineTS},
		{ContainerID: "b", Stream: "x", TS: lineTS}}, now)
	if err == nil {
		t.Error("a cursor of an unknown stream was stored")
	}
	wantCursors(t, s, id)
}

func TestPutCursors_streamsAreIndependent(t *testing.T) {
	s := open(t)
	id, later := addHost(t, s, "web1"), now.Add(time.Minute)
	cur := func(stream string, ts time.Time, n int, updated time.Time) LogCursor {
		return LogCursor{HostID: id, ContainerID: "a", Stream: stream, TS: ts, N: n, UpdatedAt: updated}
	}
	putCursors(t, s, id, now, cur("stdout", lineTS.Add(9), 0, now), cur("stderr", lineTS, 4, now))
	// stderr moves although it stays below stdout, stdout does not go back.
	putCursors(t, s, id, later, cur("stdout", lineTS.Add(8), 9, now), cur("stderr", lineTS.Add(1), 0, now))
	wantCursors(t, s, id, cur("stderr", lineTS.Add(1), 0, later), cur("stdout", lineTS.Add(9), 0, now))
	// And the other way round.
	putCursors(t, s, id, later, cur("stdout", lineTS.Add(9), 1, now), cur("stderr", lineTS, 5, now))
	wantCursors(t, s, id, cur("stderr", lineTS.Add(1), 0, later), cur("stdout", lineTS.Add(9), 1, later))
	if err := s.PutCursors(t.Context(), id, []LogCursor{cur("x", lineTS, 0, now)}, now); err == nil {
		t.Error("a cursor of an unknown stream was stored")
	}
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
			putCursors(t, s, id, now, LogCursor{ContainerID: "a", Stream: "stdout", TS: lineTS, N: 3})
			putCursors(t, s, id, later, LogCursor{ContainerID: "a", Stream: "stdout", TS: tc.ts, N: tc.n})
			want := LogCursor{HostID: id, ContainerID: "a", Stream: "stdout", TS: lineTS, N: 3, UpdatedAt: now}
			if tc.moves {
				want.TS, want.N, want.UpdatedAt = tc.ts, tc.n, later
			}
			wantCursors(t, s, id, want)
		})
	}
}

func TestPutCursors_unknownHost(t *testing.T) {
	s := open(t)
	err := s.PutCursors(t.Context(), 42, []LogCursor{{ContainerID: "a", Stream: "stdout", TS: lineTS}}, now)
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
	putCursors(t, s, id, now.Add(-time.Second), LogCursor{ContainerID: "old", Stream: "stdout", TS: lineTS})
	putCursors(t, s, id, now, LogCursor{ContainerID: "kept", Stream: "stdout", TS: lineTS})
	if n, err := s.PruneCursors(t.Context(), now); n != 1 || err != nil {
		t.Errorf("PruneCursors = %d, %v, want 1", n, err)
	}
	wantCursors(t, s, id, LogCursor{HostID: id, ContainerID: "kept", Stream: "stdout", TS: lineTS, UpdatedAt: now})
}

// SQLite may hand a removed host's id to the next one, which must not inherit its cursors.
func TestDeleteHost_removesCursors(t *testing.T) {
	s := open(t)
	web1, web2 := addHost(t, s, "web1"), addHost(t, s, "web2")
	for _, id := range []int64{web1, web2} {
		putCursors(t, s, id, now, LogCursor{ContainerID: "a", Stream: "stdout", TS: lineTS})
	}
	if err := s.DeleteHost(t.Context(), "web1"); err != nil {
		t.Fatalf("DeleteHost: %v", err)
	}
	wantCursors(t, s, web1)
	wantCursors(t, s, web2, LogCursor{HostID: web2, ContainerID: "a", Stream: "stdout", TS: lineTS, UpdatedAt: now})
}
