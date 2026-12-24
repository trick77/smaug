// Package client posts the agent's hello to the Smaug hub.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/trick77/smaug/internal/agentwire"
)

// postTimeout bounds one post on the default client.
const postTimeout = 30 * time.Second

// ErrUnauthorized is a 401: the hub rejected the token.
var ErrUnauthorized = errors.New("token rejected")

// maxErrBody caps the response body kept in a StatusError.
const maxErrBody = 512

// StatusError is any other non-2xx answer, a redirect included. Body is the start of the answer (up to 512 bytes,
// trimmed), so a 400's reason reaches the log.
type StatusError struct {
	Code int
	Body string
}

func (e *StatusError) Error() string {
	if e.Body == "" {
		return fmt.Sprintf("hub answered status %d", e.Code)
	}
	return fmt.Sprintf("hub answered status %d: %s", e.Code, e.Body)
}

// Client posts to one hub.
type Client struct {
	url, token, userAgent string
	hc                    *http.Client
}

// New builds a Client for hubURL (scheme and host, no trailing slash). A nil hc gets a client with a 30 s timeout
// that honours HTTPS_PROXY. Redirects are never followed, on any client: the Authorization header must not travel to
// another host, and a 3xx comes back as a StatusError.
func New(hubURL, token, version string, hc *http.Client) *Client {
	var c http.Client
	if hc != nil {
		c = *hc
	} else {
		c.Timeout = postTimeout
	}
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{url: hubURL + agentwire.Path, token: token, userAgent: "smaug-agent/" + version, hc: &c}
}

// Post sends h. Errors never hold the token.
func (c *Client) Post(ctx context.Context, h agentwire.Hello) error {
	body, err := json.Marshal(h)
	if err != nil {
		return fmt.Errorf("encode hello: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", c.userAgent)
	resp, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("post hello: %w", err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		_ = resp.Body.Close()
	}()
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return nil
	case resp.StatusCode == http.StatusUnauthorized:
		return ErrUnauthorized
	default:
		return &StatusError{Code: resp.StatusCode, Body: c.errBody(resp.Body)}
	}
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
