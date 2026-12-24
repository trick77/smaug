// Package logdb talks to VictoriaLogs, the store of the log lines. It is the only package that knows its HTTP API and
// LogsQL, so the log store can be replaced here.
package logdb

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Client is one VictoriaLogs server. Safe for concurrent use.
type Client struct {
	base string
	hc   *http.Client
}

// New builds a Client for base, scheme and host without a trailing slash. No client timeout: a caller's context bounds
// each request, and a live tail has no end.
func New(base string) *Client {
	return &Client{base: base, hc: &http.Client{Transport: &http.Transport{
		MaxIdleConnsPerHost: 8, IdleConnTimeout: 90 * time.Second, ResponseHeaderTimeout: 30 * time.Second,
	}}}
}

// Ping reports whether the server answers its health check.
func (c *Client) Ping(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/health", nil)
	if err != nil {
		return err
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("log store: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("log store: health answered status %d", resp.StatusCode)
	}
	return nil
}
