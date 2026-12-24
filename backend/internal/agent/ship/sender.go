package ship

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/trick77/ship/kit/logging"

	"github.com/trick77/smaug/internal/agent/client"
	"github.com/trick77/smaug/internal/agentwire"
)

// sender posts the buffer's batches one after the other. A batch leaves the buffer only when the hub has taken it, or
// refused it for good.
type sender struct {
	hub    Hub
	buf    *buffer
	status *status
	log    *slog.Logger
	outage outage
}

// run ends with ctx, or once drain is closed: then when the buffer is empty or a post fails.
func (s *sender) run(ctx context.Context, drain <-chan struct{}) {
	for {
		batch, n, ok := s.buf.next(ctx, drain)
		if !ok || !s.deliver(ctx, drain, batch) {
			return
		}
		s.buf.remove(n)
	}
}

// deliver posts b, always the same one, until the hub is done with it. It returns false when the lines have to stay.
func (s *sender) deliver(ctx context.Context, drain <-chan struct{}, b agentwire.Batch) bool {
	wait := newHubBackoff()
	for {
		// Success logs nothing at all: that line would be the next batch, for ever.
		_, err := s.hub.PostLogs(ctx, b)
		if err == nil {
			s.outage.end()
			return true
		}
		if refused(err) {
			s.outage.end()
			s.status.refused(b.Lines(), err.Error())
			s.log.Error("hub refused a log batch, dropped", "lines", b.Lines(), logging.Err(err))
			return true
		}
		if ctx.Err() != nil {
			return false // cut short by the shutdown, no fault
		}
		s.outage.fail(err)
		if closed(drain) {
			return false
		}
		timer := time.NewTimer(wait.after(err))
		select {
		case <-ctx.Done():
		case <-drain: // one last try
		case <-timer.C:
		}
		timer.Stop()
		if ctx.Err() != nil {
			return false
		}
	}
}

// refused reports whether the hub will never take the batch: sent again it would block the host's log for ever.
func refused(err error) bool {
	var se *client.StatusError
	return errors.As(err, &se) && (se.Code == http.StatusBadRequest || se.Code == http.StatusRequestEntityTooLarge)
}
