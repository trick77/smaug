package main

import (
	"bytes"
	"errors"
	"log/slog"
	"net"
	"strings"
	"syscall"
	"testing"
)

// A taken port fails the start, and the log must not claim the hub started.
func TestServe_takenPort(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0") //nolint:noctx // the test's own listener
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	t.Setenv("BACKEND_ADDR", l.Addr().String())
	t.Setenv("BACKEND_DATA_DIR", t.TempDir())
	t.Setenv("BACKEND_LOGDB_URL", "")
	t.Setenv("BACKEND_PUBLIC_URL", "")
	t.Setenv("BACKEND_AUTH_DISABLED", "true")

	var buf bytes.Buffer
	err = serve(slog.New(slog.NewJSONHandler(&buf, nil)))
	if !errors.Is(err, syscall.EADDRINUSE) {
		t.Fatalf("serve = %v, want address in use", err)
	}
	if out := buf.String(); !strings.Contains(out, `"msg":"starting"`) || strings.Contains(out, `"msg":"started"`) {
		t.Errorf("want starting and no started line in the log:\n%s", out)
	}
}
