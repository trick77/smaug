// Package agent is the hello loop: look at what runs on the host, tell the hub, repeat.
package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/trick77/ship/kit/logging"
	"github.com/trick77/ship/kit/run"

	"github.com/trick77/smaug/internal/agent/client"
	"github.com/trick77/smaug/internal/agent/collect"
	"github.com/trick77/smaug/internal/agent/config"
	"github.com/trick77/smaug/internal/agentwire"
)

// retryFirst is the wait after a failed post, doubled per failure up to agentwire.Interval.
const retryFirst = 5 * time.Second

// Status says how reading logs goes: why a container's log cannot be read, by container id, and notes on the host. It
// must not wait: the hello is the sign that the agent lives, whatever the logs do.
type Status func() (containerErrors map[string]string, notes []string)

// Collect builds one hello. Containers is nil only when no socket answered, so the hub keeps what it has; with one of
// several sockets down it holds the others' containers and Errors says which failed. What the hub would refuse is
// left out with a note: one odd container must not silence the host. A nil status adds nothing. journal says whether the
// host's journal is being read; none, or nil, when it is not.
func Collect(ctx context.Context, cfg config.Config, runtimes []*collect.Runtime, version string,
	status Status, journal ...func() bool) agentwire.Hello {
	hello := agentwire.Hello{Schema: agentwire.Schema, AgentVersion: cut(version),
		Hostname: cut(collect.Hostname(cfg.HostnameFile))}
	for _, reading := range journal {
		hello.Journal = hello.Journal || reading != nil && reading()
	}
	var logErrs map[string]string
	var notes []string
	if status != nil {
		logErrs, notes = status()
	}
	dropped := 0
	for _, rt := range runtimes {
		cs, err := rt.Containers(ctx)
		if err != nil {
			hello.Errors = append(hello.Errors, cut(err.Error()))
			continue
		}
		if hello.Containers == nil {
			hello.Containers = []agentwire.Container{}
		}
		for _, c := range cs {
			if len(c.Name) > agentwire.MaxField || len(c.Image) > agentwire.MaxField ||
				len(c.ID) > agentwire.MaxField || len(hello.Containers) == agentwire.MaxContainers {
				dropped++
				continue
			}
			c.Error = cut(logErrs[c.ID])
			hello.Containers = append(hello.Containers, c)
		}
	}
	if dropped > 0 {
		notes = append(notes, fmt.Sprintf("%d containers left out: more than %d, or a name, image or id over %d bytes",
			dropped, agentwire.MaxContainers, agentwire.MaxField))
	}
	// Leaves room for the notes: the hub refuses a longer list.
	notes = notes[:min(len(notes), agentwire.MaxErrors)]
	hello.Errors = hello.Errors[:min(len(hello.Errors), agentwire.MaxErrors-len(notes))]
	for _, n := range notes {
		hello.Errors = append(hello.Errors, cut(n))
	}
	return hello
}

// cut shortens s to the hub's field limit.
func cut(s string) string {
	if len(s) <= agentwire.MaxField {
		return s
	}
	return strings.ToValidUTF8(s[:agentwire.MaxField], "")
}

// Run posts a hello at once, then every agentwire.Interval ±10 %. A failed post is retried sooner, each time with a
// fresh collection. A hub fault, a rejected token included, never ends the loop: Run returns when ctx ends.
func Run(ctx context.Context, post func(context.Context, agentwire.Hello) error,
	collectFn func(context.Context) agentwire.Hello, log *slog.Logger) {
	var backoff time.Duration
	var last error
	first := true
	for {
		hello := collectFn(ctx)
		err := post(ctx, hello)
		if ctx.Err() != nil {
			return // a post cut short by shutdown is no hub fault
		}
		logOutcome(log, err, first || last != nil, len(hello.Containers), hello.Errors)
		first, last = false, err
		wait := jitter(agentwire.Interval)
		if err != nil {
			backoff = min(max(2*backoff, retryFirst), agentwire.Interval)
			wait = backoff
		} else {
			backoff = 0
		}
		if !run.Sleep(ctx, wait) {
			return
		}
	}
}

// jitter spreads d by ±10 %: agents started together do not post in lockstep.
func jitter(d time.Duration) time.Duration {
	f := rand.Float64()*0.2 - 0.1 //nolint:gosec // G404: spreads agents, not a secret
	return d + time.Duration(f*float64(d))
}

// logOutcome logs one post; news is the first one and the one after a failure, spelled out so a fresh install shows
// at once whether it works.
func logOutcome(log *slog.Logger, err error, news bool, containers int, collectErrs []string) {
	switch {
	case errors.Is(err, client.ErrUnauthorized):
		log.Error("hub rejected the token (AGENT_TOKEN), retrying")
	case err != nil:
		log.Warn("hub unreachable or failing, retrying", logging.Err(err))
	case news:
		log.Info("hub accepted the hello", "containers", containers, "collect_errors", collectErrs)
	default:
		log.Debug("hub accepted the hello", "containers", containers, "collect_errors", collectErrs)
	}
}
