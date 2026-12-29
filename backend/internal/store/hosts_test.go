package store

import (
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.Context(), filepath.Join(t.TempDir(), "sub", "app.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestHost_lifecycle(t *testing.T) {
	s, ctx := open(t), t.Context()
	if err := s.Ping(ctx); err != nil {
		t.Fatalf("Ping: %v", err)
	}
	if err := s.AddHost(ctx, "web1", []byte("h1"), now); err != nil {
		t.Fatalf("AddHost: %v", err)
	}
	if err := s.AddHost(ctx, "web1", []byte("h2"), now); !errors.Is(err, ErrHostExists) {
		t.Errorf("second AddHost = %v, want ErrHostExists", err)
	}
	h, ok, err := s.HostByToken(ctx, []byte("h1"))
	if err != nil || !ok || h.Name != "web1" || h.LastSeen != nil || !h.CreatedAt.Equal(now) {
		t.Fatalf("HostByToken = %+v, %v, %v", h, ok, err)
	}
	if err := s.SetHostToken(ctx, "web1", []byte("h3")); err != nil {
		t.Fatalf("SetHostToken: %v", err)
	}
	if _, ok, err := s.HostByToken(ctx, []byte("h1")); ok || err != nil {
		t.Errorf("the replaced token still resolves: %v, %v", ok, err)
	}
	if err := s.DeleteHost(ctx, "web1"); err != nil {
		t.Fatalf("DeleteHost: %v", err)
	}
	for name, err := range map[string]error{
		"SetHostToken": s.SetHostToken(ctx, "web1", []byte("x")),
		"DeleteHost":   s.DeleteHost(ctx, "web1"),
		"PutHello":     s.PutHello(ctx, h.ID, Hello{}, now),
	} {
		if !errors.Is(err, ErrNoHost) {
			t.Errorf("%s of a removed host = %v, want ErrNoHost", name, err)
		}
	}
}

// A hello without a container list (no socket answered) keeps the last known one; an empty list clears it.
func TestPutHello_containers(t *testing.T) {
	s, ctx := open(t), t.Context()
	if err := s.AddHost(ctx, "web1", []byte("h"), now); err != nil {
		t.Fatal(err)
	}
	h, _, err := s.HostByToken(ctx, []byte("h"))
	if err != nil {
		t.Fatal(err)
	}
	flow := []Container{
		{Runtime: "docker", Name: "flow", Image: "ghcr.io/trick77/flow:latest", ID: "c1", Error: "permission denied"},
		{Runtime: "docker", Name: "proxy", Image: "caddy:2", ID: "c2", Excluded: true},
	}
	for _, step := range []struct {
		hello Hello
		want  []Container
	}{
		{Hello{AgentVersion: "0.1.0", ReportedName: "web1.lan", Containers: flow}, flow},
		{Hello{CollectError: "socket down"}, flow},
		{Hello{Containers: []Container{}}, []Container{}},
	} {
		if err := s.PutHello(ctx, h.ID, step.hello, now); err != nil {
			t.Fatalf("PutHello: %v", err)
		}
		hosts, err := s.Hosts(ctx)
		if err != nil || len(hosts) != 1 {
			t.Fatalf("Hosts = %+v, %v", hosts, err)
		}
		got := hosts[0]
		if !reflect.DeepEqual(got.Containers, step.want) || got.CollectError != step.hello.CollectError ||
			got.AgentVersion != step.hello.AgentVersion || got.LastSeen == nil || !got.LastSeen.Equal(now) {
			t.Errorf("after %+v: host = %+v, want containers %+v", step.hello, got, step.want)
		}
	}
}

func TestSetJournalSince(t *testing.T) {
	s, ctx := open(t), t.Context()
	for _, name := range []string{"web1", "web2"} {
		if err := s.AddHost(ctx, name, []byte(name), now); err != nil {
			t.Fatal(err)
		}
	}
	host := func(name string) Host {
		t.Helper()
		h, ok, err := s.HostByToken(ctx, []byte(name))
		if err != nil || !ok {
			t.Fatalf("HostByToken = %v, %v", ok, err)
		}
		return h
	}
	h := host("web1")
	if h.JournalSince != nil {
		t.Errorf("journal since %v before it was set", h.JournalSince)
	}
	first := now.Add(time.Hour)
	for _, at := range []time.Time{first, first.Add(time.Hour)} {
		if err := s.SetJournalSince(ctx, h.ID, at); err != nil {
			t.Fatal(err)
		}
		if got := host("web1").JournalSince; got == nil || !got.Equal(first) {
			t.Errorf("set at %v: journal since %v, want %v", at, got, first)
		}
	}
	if got := host("web2").JournalSince; got != nil {
		t.Errorf("another host's journal since %v", got)
	}
	if err := s.DeleteHost(ctx, "web1"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetJournalSince(ctx, h.ID, first); !errors.Is(err, ErrNoHost) {
		t.Errorf("SetJournalSince of a removed host = %v, want ErrNoHost", err)
	}
}

// Marking a host forgets its announced silence, taking the mark back does not. No other host is touched.
func TestSetHostIntermittent(t *testing.T) {
	s, ctx := open(t), t.Context()
	for _, name := range []string{"nas", "web1"} {
		if err := s.AddHost(ctx, name, []byte(name), now); err != nil {
			t.Fatal(err)
		}
	}
	host := func(name string) Host {
		t.Helper()
		h, ok, err := s.HostByToken(ctx, []byte(name))
		if err != nil || !ok {
			t.Fatalf("HostByToken = %v, %v", ok, err)
		}
		return h
	}
	announce := func(name string) {
		t.Helper()
		if err := s.SetSilentNotified(ctx, host(name).ID, &now); err != nil {
			t.Fatal(err)
		}
	}
	announce("web1")
	if host("nas").Intermittent {
		t.Error("a new host is marked")
	}
	for _, on := range []bool{true, false} {
		announce("nas")
		if err := s.SetHostIntermittent(ctx, "nas", on); err != nil {
			t.Fatal(err)
		}
		if h := host("nas"); h.Intermittent != on || (h.SilentNotifiedAt == nil) != on {
			t.Errorf("set to %v: intermittent %v, silence announced %v", on, h.Intermittent, h.SilentNotifiedAt)
		}
		if h := host("web1"); h.Intermittent || h.SilentNotifiedAt == nil {
			t.Errorf("set to %v: the other host is %+v", on, h)
		}
	}
	if err := s.SetHostIntermittent(ctx, "nope", true); !errors.Is(err, ErrNoHost) {
		t.Errorf("SetHostIntermittent of an unknown host = %v, want ErrNoHost", err)
	}
}

// A list stored before containers had id, excluded and error still reads.
func TestHosts_oldContainerJSON(t *testing.T) {
	s, ctx := open(t), t.Context()
	if err := s.AddHost(ctx, "web1", []byte("h"), now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE host SET containers = ?`,
		`[{"runtime":"docker","name":"flow","image":"flow:1"}]`); err != nil {
		t.Fatal(err)
	}
	hosts, err := s.Hosts(ctx)
	if err != nil || len(hosts) != 1 {
		t.Fatalf("Hosts = %+v, %v", hosts, err)
	}
	want := []Container{{Runtime: "docker", Name: "flow", Image: "flow:1"}}
	if !reflect.DeepEqual(hosts[0].Containers, want) {
		t.Errorf("containers = %+v, want %+v", hosts[0].Containers, want)
	}
}

func TestOpen_unusablePath(t *testing.T) {
	if _, err := Open(t.Context(), t.TempDir()); err == nil {
		t.Error("Open of a directory succeeded")
	}
}
