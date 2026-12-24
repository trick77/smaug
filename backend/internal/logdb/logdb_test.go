package logdb

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestPing(t *testing.T) {
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			t.Errorf("path = %s, want /health", r.URL.Path)
		}
		w.WriteHeader(status)
	}))
	c := New(srv.URL)
	if err := c.Ping(t.Context()); err != nil {
		t.Errorf("Ping of a healthy server: %v", err)
	}
	status = http.StatusServiceUnavailable
	if err := c.Ping(t.Context()); err == nil {
		t.Error("Ping of an unhealthy server succeeded")
	}
	srv.Close()
	if err := c.Ping(t.Context()); err == nil {
		t.Error("Ping of a stopped server succeeded")
	}
}

func TestPing_badURL(t *testing.T) {
	if err := New("http://bad host").Ping(t.Context()); err == nil {
		t.Error("Ping of a malformed URL succeeded")
	}
}
