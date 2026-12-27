package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/trick77/ship/kit/waittest"
	"github.com/trick77/toolkit/notify"
)

const (
	notificationsPath = "/api/v1/settings/notifications"
	notifyTestPath    = notificationsPath + "/test"
)

// answers is a send on which the i-th channel answers errs[i].
func answers(errs ...error) SendFunc {
	return func(context.Context, notify.Message) (out []notify.Delivery, done <-chan struct{}) {
		for i, err := range errs {
			out = append(out, notify.Delivery{Channel: fmt.Sprintf("channel %d", i+1), Err: err})
		}
		return out, nil
	}
}

func withNotify(send SendFunc, channels ...Channel) func(*Deps) {
	return func(d *Deps) { d.Notify = &Notifications{Channels: channels, Send: send} }
}

func (fx *fixture) sendTest() *httptest.ResponseRecorder {
	return fx.do(http.MethodPost, notifyTestPath, "", "Authorization", "Bearer "+adminToken)
}

var (
	pushover = Channel{Type: "pushover", Label: "pushover", On: true}
	ntfyOff  = Channel{Type: "ntfy", Label: "ntfy"}
	ntfyTwo  = Channel{Type: "ntfy", Label: "ntfy 2", On: true}
)

func TestNotifications_list(t *testing.T) {
	for want, change := range map[string]func(*Deps){
		`[]`: func(*Deps) {},
		`[{"type":"pushover","label":"pushover","on":true},{"type":"ntfy","label":"ntfy","on":false}]`: withNotify(nil, pushover, ntfyOff),
	} {
		if rec := newFixture(t, change).adminGet(notificationsPath); rec.Code != http.StatusOK || rec.Body.String() != `{"channels":`+want+"}\n" {
			t.Errorf("list = %d %s, want %s", rec.Code, rec.Body, want)
		}
	}
}

func TestNotifications_noChannelOn(t *testing.T) {
	for want, change := range map[string]func(*Deps){
		"BACKEND_NOTIFY_URLS is empty":                         func(*Deps) {},
		"every channel in BACKEND_NOTIFY_URLS is switched off": withNotify(nil, ntfyOff),
	} {
		if rec := newFixture(t, change).sendTest(); rec.Code != http.StatusConflict || rec.Body.String() != `{"error":"`+want+`"}`+"\n" {
			t.Errorf("test = %d %s, want 409 %s", rec.Code, rec.Body, want)
		}
	}
}

// The channel switched off between the two takes no part, nor shifts the labels.
func TestNotifications_test(t *testing.T) {
	for _, tc := range []struct {
		errs []error
		want string
	}{
		{[]error{nil, nil}, `{"sent":["pushover","ntfy 2"],"failed":[]}`},
		{[]error{nil, errors.New("x")}, `{"sent":["pushover"],"failed":["ntfy 2"]}`},
		{[]error{errors.New("x"), errors.New("x")}, `{"sent":[],"failed":["pushover","ntfy 2"]}`},
	} {
		fx := newFixture(t, withNotify(answers(tc.errs...), pushover, ntfyOff, ntfyTwo))
		if rec := fx.sendTest(); rec.Code != http.StatusOK || rec.Body.String() != tc.want+"\n" {
			t.Errorf("test = %d %s, want %s", rec.Code, rec.Body, tc.want)
		}
	}
}

// The request ends before the channels have answered: they keep their time.
func TestNotifications_deadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sent := false
		fx := newFixture(t, withNotify(func(ctx context.Context, m notify.Message) ([]notify.Delivery, <-chan struct{}) {
			sent = true
			if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) != testTimeout || ctx.Err() != nil {
				t.Errorf("deadline %v, %v", deadline, ctx.Err())
			}
			if m != (notify.Message{Title: "Smaug", Body: "Test message, sent from Smaug's settings."}) {
				t.Errorf("message = %+v", m)
			}
			return nil, nil
		}, pushover))
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, notifyTestPath, nil)
		req.Header.Set("Authorization", "Bearer "+adminToken)
		fx.h.ServeHTTP(httptest.NewRecorder(), req)
		if !sent {
			t.Error("nothing was sent")
		}
	})
}

func TestNotifications_oneTestAtATime(t *testing.T) {
	sending, release := make(chan struct{}, 2), make(chan struct{})
	fx := newFixture(t, withNotify(func(context.Context, notify.Message) ([]notify.Delivery, <-chan struct{}) {
		sending <- struct{}{}
		<-release
		return []notify.Delivery{{}}, nil
	}, pushover))
	first := make(chan int, 1)
	go func() { first <- fx.sendTest().Code }()
	waittest.Recv(t, "the first test to be sent", sending)
	second := make(chan int, 1)
	go func() { second <- fx.sendTest().Code }()
	if code := waittest.Recv(t, "the second test's answer", second); code != http.StatusTooManyRequests {
		t.Errorf("a second test = %d, want 429", code)
	}
	close(release)
	if code := waittest.Recv(t, "the first test's answer", first); code != http.StatusOK {
		t.Errorf("the first test = %d, want 200", code)
	}
	if code := fx.sendTest().Code; code != http.StatusOK {
		t.Errorf("a later test = %d, want 200", code)
	}
}

// A service's error may quote the channel's URL. API tokens read the hub's log.
func TestNotifications_noLeak(t *testing.T) {
	var hubLog bytes.Buffer
	leaky := fmt.Errorf(`Post "https://ntfy.example.com/s3cret?auth=t0ken": %w`, errors.New("status 403"))
	fx := newFixture(t, withNotify(answers(nil, leaky), pushover, ntfyTwo), func(d *Deps) {
		d.Log = slog.New(slog.NewJSONHandler(&hubLog, &slog.HandlerOptions{Level: slog.LevelDebug}))
	})
	rec := fx.sendTest()
	for name, text := range map[string]string{"answer": rec.Body.String(), "log": hubLog.String()} {
		for _, secret := range []string{"s3cret", "t0ken", "ntfy.example.com", "403"} {
			if strings.Contains(text, secret) {
				t.Errorf("the %s holds %q: %s", name, secret, text)
			}
		}
	}
	var warnings []map[string]any
	for line := range strings.Lines(hubLog.String()) {
		var l map[string]any
		if err := json.Unmarshal([]byte(line), &l); err != nil {
			t.Fatal(err)
		}
		if l["level"] == "WARN" {
			warnings = append(warnings, l)
		}
	}
	if len(warnings) != 1 || warnings[0]["channel"] != "ntfy 2" || warnings[0]["reason"] != "refused" {
		t.Errorf("warnings = %v, want one with ntfy 2 and refused", warnings)
	}
}

func TestFailureClass(t *testing.T) {
	refused := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
	for want, errs := range map[string][]error{
		"timeout": {context.DeadlineExceeded, fmt.Errorf("x: %w", &net.DNSError{IsTimeout: true}),
			errors.New("cancelled: context deadline exceeded"), errors.New("timed out after 45s")}, // as notify words them
		"unreachable": {refused, errors.New(refused.Error()), errors.New("dial tcp: lookup x: no such host")},
		"refused":     {errors.New("status 401"), errors.New("")},
	} {
		if i := slices.IndexFunc(errs, func(err error) bool { return failureClass(err) != want }); i >= 0 {
			t.Errorf("failureClass(%q) = %s, want %s", errs[i], failureClass(errs[i]), want)
		}
	}
}
