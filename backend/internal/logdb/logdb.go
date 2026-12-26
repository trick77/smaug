// Package logdb talks to VictoriaLogs, the store of the log lines. It is the only package that knows its HTTP API and
// LogsQL, so the log store can be replaced here.
package logdb

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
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
	body := newInsertBody()
	defer body.release()
	for _, r := range recs {
		body.buf = appendRecord(body.buf, r)
	}
	q := url.Values{
		"_stream_fields": {strings.Join(streamFields, ",")},
		"_time_field":    {"_time"},
		"_msg_field":     {"_msg"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/insert/jsonline?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	req.Body, req.ContentLength = body.reader(), int64(len(body.buf))
	req.GetBody = func() (io.ReadCloser, error) { return body.reader(), nil } // for a retry on a new connection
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

// maxPooledBody is the largest buffer kept for the next insert: a rare huge batch must not hold its memory for good.
const maxPooledBody = 8 << 20

var bodies = sync.Pool{New: func() any { return new(insertBody) }}

// insertBody is the body of one insert, its buffer used again by later ones. The transport may still read a body after
// Do has returned (an early answer, a cancelled context) and is done with it only at Close, so the buffer goes back
// when Insert and all readers have let go of it.
type insertBody struct {
	buf   []byte
	users atomic.Int32
}

func newInsertBody() *insertBody {
	b, _ := bodies.Get().(*insertBody)
	b.buf = b.buf[:0]
	b.users.Store(1)
	return b
}

func (b *insertBody) release() {
	if b.users.Add(-1) == 0 && cap(b.buf) <= maxPooledBody {
		bodies.Put(b)
	}
}

// reader returns a reader of the whole body, for as long as the caller has not released it.
func (b *insertBody) reader() io.ReadCloser {
	b.users.Add(1)
	return &bodyReader{Reader: bytes.NewReader(b.buf), release: sync.OnceFunc(b.release)}
}

type bodyReader struct {
	*bytes.Reader
	release func()
}

// Close may be called more than once.
func (r *bodyReader) Close() error {
	r.release()
	return nil
}

// appendRecord appends r as a line of JSON. The fields come in any order, the store knows none.
func appendRecord(dst []byte, r Record) []byte {
	dst = append(dst, `{"_time":"`...)
	dst = r.Time.UTC().AppendFormat(dst, time.RFC3339Nano)
	dst = append(dst, `","_msg":`...)
	dst = appendQuote(dst, r.Msg)
	for k, v := range r.Fields {
		dst = append(dst, ',')
		dst = appendQuote(dst, k)
		dst = append(dst, ':')
		dst = appendQuote(dst, v)
	}
	return append(dst, "}\n"...)
}

// appendQuote appends s as a JSON string, byte for byte what a json.Encoder without HTML escaping writes. Not
// jsontext.AppendQuote: it leaves U+2028 and U+2029 as they are.
func appendQuote(dst []byte, s string) []byte {
	const hex = "0123456789abcdef"
	dst = append(dst, '"')
	start := 0 // of what is not yet appended
	for i := 0; i < len(s); {
		c := s[i]
		if c >= ' ' && c != '"' && c != '\\' && c < utf8.RuneSelf {
			i++
			continue
		}
		if c >= utf8.RuneSelf {
			r, size := utf8.DecodeRuneInString(s[i:])
			switch {
			case r == utf8.RuneError && size == 1:
				dst = append(dst, s[start:i]...)
				dst = append(dst, "\ufffd"...)
				start = i + size
			case r == '\u2028' || r == '\u2029':
				dst = append(dst, s[start:i]...)
				dst = append(dst, `\u202`...)
				dst = append(dst, hex[r&0xf])
				start = i + size
			}
			i += size
			continue
		}
		dst = append(dst, s[start:i]...)
		switch c {
		case '"', '\\':
			dst = append(dst, '\\', c)
		case '\b':
			dst = append(dst, '\\', 'b')
		case '\f':
			dst = append(dst, '\\', 'f')
		case '\n':
			dst = append(dst, '\\', 'n')
		case '\r':
			dst = append(dst, '\\', 'r')
		case '\t':
			dst = append(dst, '\\', 't')
		default:
			dst = append(dst, '\\', 'u', '0', '0', hex[c>>4], hex[c&0xf])
		}
		i++
		start = i
	}
	dst = append(dst, s[start:]...)
	return append(dst, '"')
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
