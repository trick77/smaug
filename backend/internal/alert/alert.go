// Package alert sends a message when a new problem appears (a pattern of errors, never one of warnings), when one called
// done comes back, when a host falls silent and when it is back (never one marked as not always on), and once a day a
// reminder of the announced problems that go on.
//
// What was said is in the database, marked only after a channel took the message: a failed one is tried again, less and
// less often, and a restart neither repeats nor forgets any.
package alert

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/trick77/ship/kit/logging"
	"github.com/trick77/toolkit/notify"

	"github.com/trick77/smaug/internal/logdb"
	"github.com/trick77/smaug/internal/pattern"
	"github.com/trick77/smaug/internal/store"
)

// Learning is how long the patterns of a hub that has just begun to notify, or of a host just enrolled, are taken for
// known: at first every one is new.
const Learning = 24 * time.Hour

// Arrivals says how h's new patterns begin at now, those of its containers and those of its journal. silent is whether
// the notifications want none of the host announced yet. The journal of a host enrolled long ago is as new as a new host
// is: at first everything in it would be a new problem.
func Arrivals(h store.Host, silent bool, now time.Time) (host, journal pattern.Arrival) {
	host = pattern.Arrival{Silent: silent, Known: now.Before(h.CreatedAt.Add(Learning))}
	if h.JournalSince != nil && now.Before(h.JournalSince.Add(Learning)) {
		return host, pattern.Arrival{Silent: true, Known: true}
	}
	return host, host
}

const (
	interval = time.Minute
	// hostSilence is how long after its last hello a host counts as silent. A hub that was down itself waits as long.
	hostSilence = 10 * time.Minute
	remindEvery = 24 * time.Hour
	// countRange is how far back a message's line counts reach, clockAhead how far apps' clocks may be ahead.
	countRange   = 24 * time.Hour
	clockAhead   = 24 * time.Hour
	countTimeout = 30 * time.Second
	// maxRetry is the longest wait after a failed send, it begins with interval and doubles.
	maxRetry = time.Hour
)

// What is wrong with a step of a pass, in Notifier.trouble.
const (
	stateFailed  = "failed"
	statePartial = "failed on some channels"
)

// Sender delivers a message to every channel; *notify.Channels is one.
type Sender interface {
	DeliverMessage(ctx context.Context, m notify.Message) ([]notify.Delivery, <-chan struct{})
}

// CountFunc counts the lines per pattern, as logdb's PatternCounts.
type CountFunc func(ctx context.Context, f logdb.Filter) ([]logdb.PatternCount, error)

// Notifier looks once a minute for what is to be said.
type Notifier struct {
	// Notified is told how many channels took each message sent and how many did not; nil is nobody. Set before Run.
	Notified func(sent, failed int)

	st            *store.Store
	count         CountFunc
	sender        Sender
	publicURL     string
	log           *slog.Logger
	started       time.Time
	learningUntil time.Time
	helloFailed   atomic.Int64 // when a hello last could not be stored, in unix nanoseconds; 0 = never

	// The rest belongs to Run.

	reminded time.Time
	// unsaved are the marks of sent messages the database did not take. Nothing more is said before it does: a full disk
	// would repeat the same message every minute.
	unsaved []func(context.Context) error
	// trouble is what does not work at the moment, and how: it is logged when that changes, not in every pass.
	trouble map[string]string
	// retries holds the steps whose last send failed.
	retries map[string]retry
}

// retry is when a step may send again, and how long it had to wait for that.
type retry struct {
	at    time.Time
	delay time.Duration
}

// New returns the notifier of a hub that starts now. The first one ever begins the learning time. Without a publicURL
// the messages have no links.
func New(ctx context.Context, st *store.Store, count CountFunc, sender Sender, publicURL string, log *slog.Logger) (*Notifier, error) {
	now := time.Now()
	state, err := st.StartAlerts(ctx, now.Add(Learning))
	if err != nil {
		return nil, err
	}
	return &Notifier{st: st, count: count, sender: sender, publicURL: publicURL, log: log.With("area", "alert"),
		started: now, learningUntil: state.LearningUntil, reminded: state.RemindedAt, trouble: map[string]string{},
		retries: map[string]retry{}}, nil
}

// HelloFailed notes that the hub could not store a hello: how long the hosts have been silent is not known then. Safe for
// concurrent use.
func (n *Notifier) HelloFailed() { n.helloFailed.Store(time.Now().UnixNano()) }

// SilentPatterns reports whether the patterns a host enrolled at a time brings now are taken for known. Safe for
// concurrent use.
func (n *Notifier) SilentPatterns(enrolled time.Time) bool {
	now := time.Now()
	return now.Before(n.learningUntil) || now.Before(enrolled.Add(Learning))
}

// Run looks every minute until ctx ends.
func (n *Notifier) Run(ctx context.Context) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			n.pass(ctx)
		}
	}
}

func (n *Notifier) pass(ctx context.Context) {
	if !n.save(ctx) {
		return
	}
	for _, step := range []func(context.Context){n.hosts, n.newPatterns, n.remind} {
		if ctx.Err() != nil {
			return
		}
		step(ctx)
	}
}

func (n *Notifier) hosts(ctx context.Context) {
	hosts, err := n.st.Hosts(ctx)
	if n.failed(ctx, "read hosts", err) {
		return
	}
	now := time.Now()
	// Only a hub that could take every hello of that time knows who was silent.
	listened := now.Sub(n.started) >= hostSilence && now.Sub(time.Unix(0, n.helloFailed.Load())) >= hostSilence
	var silent, back []store.Host
	for _, h := range hosts {
		if h.Intermittent {
			// A message under way when the owner marked the host left its mark afterwards.
			if h.SilentNotifiedAt != nil {
				n.failed(ctx, "clear silent mark", n.st.SetSilentNotified(ctx, h.ID, nil))
			}
			continue
		}
		if h.LastSeen == nil {
			continue
		}
		quiet := now.Sub(*h.LastSeen) >= hostSilence
		switch {
		case quiet && h.SilentNotifiedAt == nil && listened:
			silent = append(silent, h)
		case !quiet && h.SilentNotifiedAt != nil:
			back = append(back, h)
		}
	}
	mark := func(hosts []store.Host, at *time.Time) func(context.Context) error {
		return func(ctx context.Context) error {
			for _, h := range hosts {
				if err := n.st.SetSilentNotified(ctx, h.ID, at); err != nil {
					return err
				}
			}
			return nil
		}
	}
	n.say(ctx, "send silent hosts", len(silent), func() notify.Message { return silentMessage(silent) }, mark(silent, &now))
	n.say(ctx, "send returned hosts", len(back), func() notify.Message { return backMessage(back) }, mark(back, nil))
}

func (n *Notifier) newPatterns(ctx context.Context) {
	const sendNew, sendReturned = "send new problems", "send returned problems"
	ps, err := n.st.PendingPatterns(ctx)
	if n.failed(ctx, "read new problems", err) {
		return
	}
	var fresh, returned []finding
	for _, p := range ps {
		if p.ReturnedAt != nil {
			returned = append(returned, finding{Pattern: p})
		} else {
			fresh = append(fresh, finding{Pattern: p})
		}
	}
	// Only for what is sent now: each count scans a day's lines.
	if len(fresh) > 0 && n.due(sendNew) || len(returned) > 0 && n.due(sendReturned) {
		// Without the log store the news goes out without its counts.
		counts, err := n.counts(ctx)
		n.failed(ctx, "count new problems", err)
		for _, found := range [][]finding{fresh, returned} {
			for i := range found {
				found[i].lines = counts[found[i].ID].Count
			}
		}
	}
	mark := func(found []finding) func(context.Context) error {
		ids := make([]string, len(found))
		for i, f := range found {
			ids[i] = f.ID
		}
		return func(ctx context.Context) error { return n.st.SetPatternsNotified(ctx, ids, time.Now()) }
	}
	n.say(ctx, sendNew, len(fresh), func() notify.Message { return newMessage(fresh, n.publicURL) }, mark(fresh))
	if len(n.unsaved) > 0 {
		return // see there
	}
	n.say(ctx, sendReturned, len(returned), func() notify.Message { return returnedMessage(returned, n.publicURL) },
		mark(returned))
}

// remind is due once a day, whether there is something to say or not.
func (n *Notifier) remind(ctx context.Context) {
	const what = "send reminder"
	now := time.Now()
	if now.Sub(n.reminded) < remindEvery || !n.due(what) {
		return
	}
	ps, err := n.st.NotifiedPatterns(ctx)
	if n.failed(ctx, "read announced patterns", err) {
		return
	}
	var found []finding
	if len(ps) > 0 {
		counts, err := n.counts(ctx)
		if ctx.Err() != nil {
			return // the hub stops: nothing found then says nothing about the day
		}
		// Without the log store the patterns' own last lines decide, and the reminder goes out without its counts: another
		// try would scan a day's lines every minute.
		uncounted := n.failed(ctx, "count announced patterns", err)
		for _, p := range ps {
			c := counts[p.ID]
			if uncounted {
				c = logdb.PatternCount{}
				if !p.LastLineAt.Before(now.Add(-countRange)) {
					c.Last = p.LastLineAt
				}
			}
			if c.Last.After(*p.NotifiedAt) {
				found = append(found, finding{p, c.Count})
			}
		}
		slices.SortStableFunc(found, func(a, b finding) int { return cmp.Compare(b.lines, a.lines) })
	}
	mark := func(ctx context.Context) error {
		n.reminded = now
		return n.st.SetReminded(ctx, now)
	}
	if !n.say(ctx, what, len(found), func() notify.Message { return reminderMessage(found, n.publicURL) }, mark) {
		n.unsaved = append(n.unsaved, mark)
		n.save(ctx)
	}
}

// counts is the lines per pattern in countRange, by id, those of a group's members with the group's.
func (n *Notifier) counts(ctx context.Context) (map[string]logdb.PatternCount, error) {
	ctx, cancel := context.WithTimeout(ctx, countTimeout)
	defer cancel()
	now := time.Now()
	list, err := n.count(ctx, logdb.Filter{Start: now.Add(-countRange), End: now.Add(clockAhead)})
	if err != nil {
		return nil, err
	}
	members, err := n.st.GroupMembers(ctx)
	if err != nil {
		return nil, err
	}
	groupOf := make(map[string]string, len(members))
	for _, m := range members {
		groupOf[m.ID] = m.GroupID
	}
	return logdb.FoldCounts(list, groupOf), nil
}

// say sends the message about count things and then saves its mark. It reports false when there was nothing to say; what
// names the sending, in the log too. The end of ctx cuts the sending off: what a channel has taken by then is sent.
func (n *Notifier) say(ctx context.Context, what string, count int, message func() notify.Message, mark func(context.Context) error) bool {
	if count == 0 {
		if n.trouble[what] == stateFailed { // what was not sent is moot by now: the next failure is a new one
			delete(n.trouble, what)
		}
		delete(n.retries, what)
		return false
	}
	if ctx.Err() != nil || !n.due(what) {
		return true
	}
	tried := time.Now()
	deliveries, _ := n.sender.DeliverMessage(ctx, message())
	if n.Notified != nil {
		failed := 0
		for _, d := range deliveries {
			if d.Err != nil {
				failed++
			}
		}
		n.Notified(len(deliveries)-failed, failed)
	}
	err := sendError(deliveries)
	n.failed(ctx, what, err)
	if err != nil && !partial(err) {
		delay := min(max(2*n.retries[what].delay, interval), maxRetry)
		n.retries[what] = retry{tried.Add(delay), delay}
		return true
	}
	clear(n.retries) // the channels work, for the other steps too
	n.unsaved = append(n.unsaved, mark)
	n.save(ctx)
	return true
}

// due reports whether a step may send, after a failure it has to wait.
func (n *Notifier) due(what string) bool { return !time.Now().Before(n.retries[what].at) }

// sendError is what notify's SendMessage makes of the deliveries, nil when every channel took the message. Its text goes
// to the log, so of a channel's error it has only the class: a service's text may hold the channel's URL with its token,
// and API tokens read the hub's log.
func sendError(deliveries []notify.Delivery) error {
	var failed, texts []string
	for _, d := range deliveries {
		if d.Err != nil {
			failed = append(failed, d.Channel)
			texts = append(texts, d.Channel+": "+FailureClass(d.Err))
		}
	}
	if len(failed) == 0 {
		return nil
	}
	return &notify.SendError{Failed: failed, Partial: len(failed) < len(deliveries), Err: errors.New(strings.Join(texts, "; "))}
}

// FailureClass says in one fixed word why a delivery failed. By the text too: notify wraps no error, it would leak the
// credentials it has scrubbed.
func FailureClass(err error) string {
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

// partial reports whether some channel took the message. It counts as sent: the next try would repeat it there.
func partial(err error) bool {
	var se *notify.SendError
	return errors.As(err, &se) && se.Partial
}

// save writes the marks of what was said, false when the database still does not take them. A hub about to stop saves
// them too.
func (n *Notifier) save(ctx context.Context) bool {
	for len(n.unsaved) > 0 {
		if n.failed(ctx, "save what was sent", n.unsaved[0](context.WithoutCancel(ctx))) {
			return false
		}
		n.unsaved = n.unsaved[1:]
	}
	return true
}

// failed reports whether err is one. It logs the first failure of what, a failure of another kind and the first success
// again.
func (n *Notifier) failed(ctx context.Context, what string, err error) bool {
	state := ""
	switch {
	case partial(err):
		state = statePartial
	case err != nil:
		state = stateFailed
	}
	before := n.trouble[what]
	switch {
	case state == before || ctx.Err() != nil:
	case state == "":
		delete(n.trouble, what)
		n.log.Info("notifications work again", "step", what)
	default:
		n.trouble[what] = state
		n.log.Warn("notifications do not work", "step", what, "state", state, logging.Err(err))
	}
	return err != nil
}
