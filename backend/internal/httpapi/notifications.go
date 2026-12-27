package httpapi

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/trick77/ship/kit/httpx"
	"github.com/trick77/toolkit/notify"
)

// testTimeout is how long the channels may take for a test message, together.
const testTimeout = 30 * time.Second

// testMessage is what a test sends.
var testMessage = notify.Message{Title: "Smaug", Body: "Test message, sent from Smaug's settings."}

// Channel is one place notifications go to. Never its URL or a part of that: it holds a credential.
type Channel struct {
	Type  string `json:"type"` // the URL's scheme
	Label string `json:"label"`
	On    bool   `json:"on"`
}

// SendFunc delivers a message to the channels that are on and reports each, in their order; notify.Channels'
// DeliverMessage is one.
type SendFunc func(ctx context.Context, m notify.Message) ([]notify.Delivery, <-chan struct{})

// Notifications is the configured channels, on and off, and the way to those that are on.
type Notifications struct {
	Channels []Channel
	Send     SendFunc

	testing sync.Mutex // held while a test is in flight
}

func (n *Notifications) on() []Channel {
	var on []Channel
	for _, c := range n.Channels {
		if c.On {
			on = append(on, c)
		}
	}
	return on
}

func (a *api) getNotifications(w http.ResponseWriter, _ *http.Request) {
	channels := []Channel{}
	if a.d.Notify != nil {
		channels = append(channels, a.d.Notify.Channels...)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string][]Channel{"channels": channels})
}

// testResult is POST /api/v1/settings/notifications/test's answer, the channels' labels.
type testResult struct {
	Sent   []string `json:"sent"`
	Failed []string `json:"failed"`
}

func (a *api) testNotifications(w http.ResponseWriter, r *http.Request) {
	n := a.d.Notify
	if n == nil || len(n.Channels) == 0 {
		httpx.WriteError(w, http.StatusConflict, "BACKEND_NOTIFY_URLS is empty")
		return
	}
	on := n.on()
	if len(on) == 0 {
		httpx.WriteError(w, http.StatusConflict, "every channel in BACKEND_NOTIFY_URLS is switched off")
		return
	}
	if !n.testing.TryLock() {
		httpx.WriteError(w, http.StatusTooManyRequests, "a test is already being sent")
		return
	}
	defer n.testing.Unlock()
	// Not cancelled with the request: a closed tab would make the channels look broken.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), testTimeout)
	defer cancel()
	deliveries, _ := n.Send(ctx, testMessage)
	res := testResult{Sent: []string{}, Failed: []string{}}
	for i, d := range deliveries {
		label := on[i].Label
		if d.Err == nil {
			res.Sent = append(res.Sent, label)
			continue
		}
		res.Failed = append(res.Failed, label)
		// Never the error: a service's text may hold the channel's URL with its token, and API tokens read this log.
		a.d.Log.WarnContext(r.Context(), "test notification not delivered", "channel", label, "reason", failureClass(d.Err))
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

// failureClass says in one fixed word why a delivery failed. By the text too: notify wraps no error, it would leak the
// credentials it has scrubbed.
func failureClass(err error) string {
	has := func(parts ...string) bool {
		for _, p := range parts {
			if strings.Contains(err.Error(), p) {
				return true
			}
		}
		return false
	}
	var ne net.Error
	isNet := errors.As(err, &ne)
	switch {
	case errors.Is(err, context.DeadlineExceeded), isNet && ne.Timeout(),
		has("deadline exceeded", "timed out after", "i/o timeout", "Client.Timeout", "connection timed out"):
		return "timeout"
	case isNet, has("dial tcp", "connection refused", "connection reset", "no such host", "no route to host",
		"network is unreachable"):
		return "unreachable"
	default:
		return "refused"
	}
}
