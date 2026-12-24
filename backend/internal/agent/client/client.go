// Package client talks to the Smaug hub: it posts the agent's hello and log batches and gets its log cursors.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/trick77/smaug/internal/agentwire"
)

const (
	// postTimeout bounds a hello, logsTimeout a request about logs, on the default clients.
	postTimeout = 30 * time.Second
	logsTimeout = 60 * time.Second
	// maxAnswer caps a decoded answer. Cursors take some 200 bytes per container, removed ones included.
	maxAnswer = 32 << 20
)

// ErrUnauthorized is a 401: the hub rejected the token.
var ErrUnauthorized = errors.New("token rejected")

// maxErrBody caps the response body kept in a StatusError.
const maxErrBody = 512

// StatusError is any other non-2xx answer, a redirect included. Body is the start of the answer (up to 512 bytes,
// trimmed), so a 400's reason reaches the log.
type StatusError struct {
	Code       int
	Body       string
	RetryAfter time.Duration // the answer's Retry-After, 0 without one
}

func (e *StatusError) Error() string {
	if e.Body == "" {
		return fmt.Sprintf("hub answered status %d", e.Code)
	}
	return fmt.Sprintf("hub answered status %d: %s", e.Code, e.Body)
}

// Client talks to one hub. Its errors never hold the token.
type Client struct {
	hub, token, userAgent string
	hello                 *http.Client
	logs                  *http.Client // batches and cursors
}

// New builds a Client for hubURL (scheme and host, no trailing slash). A nil hc gets clients that honour HTTPS_PROXY,
// with a timeout of 30 s for a hello and 60 s for logs. Redirects are never followed, on any client: the
// Authorization header must not travel to another host, and a 3xx comes back as a StatusError.
func New(hubURL, token, version string, hc *http.Client) *Client {
	build := func(timeout time.Duration) *http.Client {
		c := http.Client{Timeout: timeout}
		if hc != nil {
			c = *hc
		}
		c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		return &c
	}
	return &Client{hub: hubURL, token: token, userAgent: "smaug-agent/" + version,
		hello: build(postTimeout), logs: build(logsTimeout)}
}

// Post sends h.
func (c *Client) Post(ctx context.Context, h agentwire.Hello) error {
	body, err := json.Marshal(h)
	if err != nil {
		return fmt.Errorf("encode hello: %w", err)
	}
	if err := c.do(ctx, c.hello, http.MethodPost, agentwire.Path, "", body, nil); err != nil {
		return fmt.Errorf("post hello: %w", err)
	}
	return nil
}

// PostLogs sends b. Without an error the hub has stored it. A 2xx whose answer does not read as a BatchResult is an
// error: a proxy's page is no proof, and a batch sent twice does no harm.
func (c *Client) PostLogs(ctx context.Context, b agentwire.Batch) (agentwire.BatchResult, error) {
	body, err := agentwire.EncodeBatch(b)
	if err != nil {
		return agentwire.BatchResult{}, err
	}
	var res agentwire.BatchResult
	if err := c.do(ctx, c.logs, http.MethodPost, agentwire.LogsPath, "gzip", body, &res); err != nil {
		return agentwire.BatchResult{}, fmt.Errorf("post logs: %w", err)
	}
	return res, nil
}

// Cursors asks how far the hub has stored this host's containers.
func (c *Client) Cursors(ctx context.Context) (agentwire.Cursors, error) {
	var res agentwire.Cursors
	if err := c.do(ctx, c.logs, http.MethodGet, agentwire.CursorsPath, "", nil, &res); err != nil {
		return agentwire.Cursors{}, fmt.Errorf("get cursors: %w", err)
	}
	return res, nil
}

// do sends one request, body as JSON in the given encoding, and decodes a 2xx answer into out unless that is nil.
func (c *Client) do(ctx context.Context, hc *http.Client, method, path, encoding string, body []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, c.hub+path, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("User-Agent", c.userAgent)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if encoding != "" {
		req.Header.Set("Content-Encoding", encoding)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		_ = resp.Body.Close()
	}()
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return ErrUnauthorized
	case resp.StatusCode < 200 || resp.StatusCode >= 300:
		return &StatusError{Code: resp.StatusCode, Body: c.errBody(resp.Body),
			RetryAfter: retryAfter(resp.Header.Get("Retry-After"))}
	case out == nil:
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxAnswer)).Decode(out); err != nil {
		return fmt.Errorf("decode the answer: %w", err)
	}
	return nil
}

// retryAfter reads a Retry-After header in seconds; 0 for anything else, the date form included.
func retryAfter(h string) time.Duration {
	n, err := strconv.ParseUint(strings.TrimSpace(h), 10, 31) // 31 bits of seconds fit a Duration
	if err != nil {
		return 0
	}
	return time.Duration(n) * time.Second
}

// minTokenPiece is the shortest token prefix errBody removes from the end of what it read.
const minTokenPiece = 4

// errBody reads the start of an error answer as one trimmed line. A hub that echoes the request must not put the
// token into a log line: the whole token is replaced, a piece of it the read limit cut off at the end is removed,
// and only then is the text capped and its whitespace collapsed (collapsing first could pull a piece under the cap).
func (c *Client) errBody(r io.Reader) string {
	b, _ := io.ReadAll(io.LimitReader(r, int64(maxErrBody+len(c.token))))
	// Invalid bytes go first: dropped after the replacement, they could join two pieces back into the token.
	s := strings.ToValidUTF8(string(b), "")
	if c.token != "" {
		s = strings.ReplaceAll(s, c.token, "[token]")
		for n := min(len(c.token)-1, len(s)); n >= minTokenPiece; n-- {
			if strings.HasSuffix(s, c.token[:n]) {
				s = s[:len(s)-n]
				break
			}
		}
	}
	if len(s) > maxErrBody {
		s = strings.ToValidUTF8(s[:maxErrBody], "") // only a rune split at the cut goes
	}
	return strings.Join(strings.Fields(s), " ")
}
