package ship

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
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

// parcel is a batch ready to be posted.
type parcel struct {
	body  []byte
	lines int
	batch agentwire.Batch // only without a body: encoding failed
}

// run ends with ctx, or once drain is closed: then when the buffer is empty or a post fails. A second goroutine, gone
// when run returns, encodes the next batch while one is posted.
func (s *sender) run(ctx context.Context, drain <-chan struct{}) {
	ctx, stop := context.WithCancel(ctx)
	parcels := make(chan parcel) // no capacity: with one, a third batch would be encoded
	var encoding sync.WaitGroup
	defer encoding.Wait()
	defer stop()
	encoding.Go(func() { s.encode(ctx, drain, parcels) })
	for p := range parcels {
		if ctx.Err() != nil || !s.deliver(ctx, drain, p) {
			return
		}
		s.buf.remove(p.lines)
	}
}

// encode hands the buffer's batches to out in order and closes it when next has no more.
func (s *sender) encode(ctx context.Context, drain <-chan struct{}, out chan<- parcel) {
	defer close(out)
	for {
		batch, n, ok := s.buf.next(ctx, drain)
		if !ok {
			return
		}
		p := parcel{lines: n}
		var err error
		if p.body, err = agentwire.EncodeBatch(batch); err != nil {
			p.batch = batch // post tries again and reports it
		}
		select {
		case out <- p:
		case <-ctx.Done():
			return
		}
	}
}

// post sends p. A batch that cannot be encoded counts as a failed post: its lines stay.
func (s *sender) post(ctx context.Context, p *parcel) error {
	if p.body == nil {
		body, err := agentwire.EncodeBatch(p.batch)
		if err != nil {
			return err
		}
		p.body, p.batch = body, agentwire.Batch{}
	}
	_, err := s.hub.PostLogs(ctx, p.body)
	return err
}

// deliver posts p, always the same bytes, until the hub is done with it. It returns false when the lines have to stay.
func (s *sender) deliver(ctx context.Context, drain <-chan struct{}, p parcel) bool {
	wait := newHubBackoff()
	for {
		// Success logs nothing at all: that line would be the next batch, for ever.
		err := s.post(ctx, &p)
		if err == nil {
			s.outage.end()
			return true
		}
		if refused(err) {
			s.outage.end()
			s.status.refused(p.lines, err.Error())
			s.log.Error("hub refused a log batch, dropped", "lines", p.lines, logging.Err(err))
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
