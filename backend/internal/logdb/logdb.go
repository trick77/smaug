// Package logdb talks to VictoriaLogs, the store of the log lines. It is the only package that knows its HTTP API and
// LogsQL, so the log store can be replaced here.
package logdb

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// What VictoriaLogs takes per record (its defaults, measured on v1.56). It answers 200 past them too: a record with
// too many fields or too long a line is dropped, one with too long a field name lands in the empty stream as one JSON
// text. So whoever builds a Record keeps them.
const (
	MaxFields      = 998       // entries of Record.Fields: -insert.maxFieldsPerLine=1000 less _time and _msg
	MaxFieldName   = 128       // bytes
	MaxRecordBytes = 256 << 10 // the record as one JSON line: -insert.maxLineSizeBytes
)

// Record is one log line as the store keeps it.
type Record struct {
	Time   time.Time
	Msg    string            // never empty
	Fields map[string]string // flat; must not hold _time, _msg, _stream, _stream_id
}

// Client is one VictoriaLogs server. Safe for concurrent use.
type Client struct {
	base    string
	hc      *http.Client
	statsHC *http.Client // for stats queries only
}

// New builds a Client for base, scheme and host without a trailing slash. No client timeout: a caller's context bounds
// each request, and a live tail has no end. Redirects are not followed: a 302 turns a POST into a GET without the body,
// whose 200 would pass for stored records.
func New(base string) *Client {
	client := func(headerTimeout time.Duration) *http.Client {
		return &http.Client{
			Transport: &http.Transport{
				MaxIdleConnsPerHost: 8, IdleConnTimeout: 90 * time.Second, ResponseHeaderTimeout: headerTimeout,
			},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	// The store sends nothing of a stats answer, its header included, before the scan has ended: a header timeout would
	// cut a long one whatever its caller allows. Only the context bounds it.
	return &Client{base: base, hc: client(30 * time.Second), statsHC: client(0)}
}

// Insert writes recs, in order. streamFields name the fields that identify a log stream. It returns nil only after
// the server answered 2xx; any other outcome is an error and nothing may be assumed stored. A 2xx does not cover
// records outside the server's retention or past the limits above: it drops those with a warning in its own log.
func (c *Client) Insert(ctx context.Context, streamFields []string, recs []Record) error {
	if len(recs) == 0 {
		return nil
	}
	var body bytes.Buffer
	enc := json.NewEncoder(&body) // ends each object with the newline the format wants
	enc.SetEscapeHTML(false)
	line := map[string]string{}
	for _, r := range recs {
		clear(line)
		for k, v := range r.Fields {
			line[k] = v
		}
		line["_time"] = r.Time.UTC().Format(time.RFC3339Nano)
		line["_msg"] = r.Msg
		if err := enc.Encode(line); err != nil {
			return fmt.Errorf("log store: encode record: %w", err)
		}
	}
	q := url.Values{
		"_stream_fields": {strings.Join(streamFields, ",")},
		"_time_field":    {"_time"},
		"_msg_field":     {"_msg"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/insert/jsonline?"+q.Encode(), &body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-ndjson")
	resp, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("log store: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	start, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10)) // so the connection is reused
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("log store: insert answered status %d: %s", resp.StatusCode, bytes.TrimSpace(start))
	}
	return nil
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
