package alert

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/trick77/ship/kit/sqlitex"
	"github.com/trick77/toolkit/notify"

	"github.com/trick77/smaug/internal/logdb"
	"github.com/trick77/smaug/internal/pattern"
	"github.com/trick77/smaug/internal/store"
)

const day = 24 * time.Hour

// fixture is a notifier over a real database, with a channel and a log store that answer what the test sets. Its clock
// is the synctest bubble's.
type fixture struct {
	t        *testing.T
	path     string
	st       *store.Store
	patterns *pattern.Registry
	n        *Notifier
	stop     func()

	// mu guards the rest. The test holds it, but not in wait.
	mu       sync.Mutex
	logged   bytes.Buffer
	channels []error          // what each channel answers; errHangs = nothing
	sent     []notify.Message // what some channel took
	tried    []time.Time      // when a send began
	counts   []logdb.PatternCount
	countErr error // errHangs = no answer before the end of the count's context
	counted  int
}

// Write takes what the notifier logs.
func (fx *fixture) Write(p []byte) (int, error) {
	fx.mu.Lock()
	defer fx.mu.Unlock()
	return fx.logged.Write(p)
}

var (
	errDown  = errors.New("refused")
	errHangs = errors.New("no answer")

	up, down, half = []error{nil}, []error{errDown}, []error{errDown, nil}
)

// DeliverMessage waits for a channel that hangs as long as notify's does.
func (fx *fixture) DeliverMessage(ctx context.Context, m notify.Message) (out []notify.Delivery, done <-chan struct{}) {
	fx.mu.Lock()
	defer fx.mu.Unlock()
	fx.tried = append(fx.tried, time.Now())
	hangs := false
	for i, err := range fx.channels {
		out = append(out, notify.Delivery{Channel: fmt.Sprintf("channel %d (smtp)", i+1), Err: err})
		hangs = hangs || errors.Is(err, errHangs)
	}
	if slices.Contains(fx.channels, nil) {
		fx.sent = append(fx.sent, m)
	}
	if hangs {
		fx.mu.Unlock()
		defer fx.mu.Lock()
		select {
		case <-ctx.Done():
		case <-time.After(notify.SendTimeout):
		}
	}
	return out, nil
}

// run calls test in a bubble, with a notifier that has just been switched on.
func run(t *testing.T, test func(t *testing.T, fx *fixture)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		fx := &fixture{t: t, path: filepath.Join(t.TempDir(), "app.db"), channels: up}
		fx.mu.Lock()
		fx.start()
		defer func() { fx.stop() }()
		test(t, fx)
	})
}

// learned is run after the learning time.
func learned(t *testing.T, test func(t *testing.T, fx *fixture)) {
	t.Helper()
	run(t, func(t *testing.T, fx *fixture) {
		fx.wait(day)
		test(t, fx)
	})
}

// start is a start of the hub, stop its end.
func (fx *fixture) start() {
	fx.t.Helper()
	ctx, cancel := context.WithCancel(fx.t.Context())
	var err error
	if fx.st, err = store.Open(ctx, fx.path); err != nil {
		fx.t.Fatal(err)
	}
	if fx.patterns, err = pattern.NewRegistry(ctx, fx.st, time.Now); err != nil {
		fx.t.Fatal(err)
	}
	count := func(ctx context.Context, _ logdb.Filter) ([]logdb.PatternCount, error) {
		fx.mu.Lock()
		defer fx.mu.Unlock()
		fx.counted++
		if errors.Is(fx.countErr, errHangs) {
			fx.mu.Unlock()
			defer fx.mu.Lock()
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return fx.counts, fx.countErr
	}
	if fx.n, err = New(ctx, fx.st, count, fx, "https://logs.example.com", slog.New(slog.NewTextHandler(fx, nil))); err != nil {
		fx.t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		fx.n.Run(ctx)
	}()
	fx.stop = func() {
		cancel()
		fx.mu.Unlock()
		<-done
		fx.mu.Lock()
		if err := fx.st.Close(); err != nil {
			fx.t.Error(err)
		}
	}
}

func (fx *fixture) restart() {
	fx.t.Helper()
	fx.stop()
	fx.start()
}

// wait lets d pass and the last pass in it end.
func (fx *fixture) wait(d time.Duration) {
	fx.mu.Unlock()
	defer fx.mu.Lock()
	time.Sleep(d)
	synctest.Wait()
}

// line is a line of app flow from a host enrolled at a time; it returns its pattern's id.
func (fx *fixture) line(level, template string, enrolled time.Time) string {
	fx.t.Helper()
	ids, err := fx.patterns.Assign(fx.t.Context(), []pattern.Candidate{{App: "flow", Level: level,
		Template: template, Time: time.Now(), Arrival: pattern.Arrival{Silent: fx.n.SilentPatterns(enrolled)}}})
	if err != nil {
		fx.t.Fatal(err)
	}
	return ids[0]
}

func (fx *fixture) set(id string, state store.PatternState) {
	fx.t.Helper()
	if err := fx.patterns.SetState(fx.t.Context(), id, state); err != nil {
		fx.t.Fatal(err)
	}
}

func (fx *fixture) mute(id string, muted bool) {
	fx.t.Helper()
	state := store.StateNew
	if muted {
		state = store.StateIgnored
	}
	fx.set(id, state)
}

// wantTitles compares the titles sent since the last call.
func (fx *fixture) wantTitles(when string, want ...string) {
	fx.t.Helper()
	var got []string
	for _, m := range fx.sent {
		got = append(got, m.Title)
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		fx.t.Errorf("%s: sent %q, want %q", when, got, want)
	}
	fx.sent = nil
}

// wantLogged compares how many lines of these levels were logged since the last call.
func (fx *fixture) wantLogged(when string, warn, info int) {
	fx.t.Helper()
	out := fx.logged.String()
	if w, i := strings.Count(out, "level=WARN"), strings.Count(out, "level=INFO"); w != warn || i != info {
		fx.t.Errorf("%s: %d warnings and %d infos, want %d and %d:\n%s", when, w, i, warn, info, out)
	}
	fx.logged.Reset()
}

// long is when a host was enrolled that is not new.
var long = time.Time{}

const oneNew = "Smaug: 1 new problem"

func TestNewPattern(t *testing.T) {
	learned(t, func(t *testing.T, fx *fixture) {
		id := fx.line("error", "call to <*> failed", long)
		fx.counts = []logdb.PatternCount{{ID: "other", Count: 5}, {ID: id, Count: 12}}
		fx.line("info", "started", long)
		fx.line("", "ERROR of no level", long)
		fx.wait(time.Minute)
		if len(fx.sent) != 1 || fx.sent[0] != (notify.Message{Title: oneNew, Severity: notify.High,
			Body: "flow · error · call to ‹∗› failed (12 lines)\nhttps://logs.example.com/?problem=" + id}) {
			t.Errorf("sent %+v", fx.sent)
		}
		fx.sent = nil
		fx.line("error", "call to <*> failed", long)
		fx.wait(time.Hour)
		fx.wantTitles("known by now")

		fx.countErr = errors.New("log store down")
		fx.line("error", "without the log store", long)
		fx.wait(time.Minute)
		if len(fx.sent) != 1 || !strings.HasPrefix(fx.sent[0].Body, "flow · error · without the log store\n") {
			t.Errorf("without counts: %+v", fx.sent)
		}
	})
}

// A warning is never announced: not as new, not in the reminder, not when it is back. An error beside it is, each time.
func TestWarning(t *testing.T) {
	learned(t, func(t *testing.T, fx *fixture) {
		only := func(when, title string) {
			t.Helper()
			if len(fx.sent) != 1 || fx.sent[0].Title != title || strings.Contains(fx.sent[0].Body, "warn") {
				t.Errorf("%s: sent %+v, want only %q about the error", when, fx.sent, title)
			}
			fx.sent = nil
		}
		ids := []string{fx.line("warn", "a", long), fx.line("error", "b", long)}
		fx.wait(time.Minute)
		only("new", oneNew)

		fx.set(ids[0], store.StateKnown)
		later := time.Now().Add(day)
		fx.counts = []logdb.PatternCount{{ID: ids[0], Count: 2, Last: later}, {ID: ids[1], Count: 1, Last: later}}
		fx.wait(day)
		only("a day later", "Smaug: 1 problem goes on")

		for _, id := range ids {
			fx.set(id, store.StateDone)
		}
		fx.wait(2 * time.Hour)
		fx.line("warn", "a", long)
		fx.line("error", "b", long)
		fx.wait(time.Minute)
		only("back", oneBack)
		if n, err := fx.st.CountNewProblems(t.Context()); err != nil || n != 2 {
			t.Errorf("%d new problems on the Overview, %v, want both", n, err)
		}
	})
}

func TestLearning(t *testing.T) {
	run(t, func(_ *testing.T, fx *fixture) {
		fx.line("error", "at once", long)
		fx.wait(23 * time.Hour)
		fx.restart() // does not begin it anew
		fx.line("error", "just before its end", long)
		fx.wait(time.Hour)
		fx.wantTitles("while learning")
		fx.line("error", "after it", long)
		fx.line("error", "at once", long)
		fx.wait(time.Minute)
		fx.wantTitles("after the learning time", oneNew)
		fx.wantLogged("whole time", 0, 0)
	})
}

func TestNewHost(t *testing.T) {
	learned(t, func(_ *testing.T, fx *fixture) {
		enrolled := time.Now()
		fx.line("error", "on the new host", enrolled)
		fx.line("error", "on the old host", long)
		fx.wait(time.Minute)
		fx.wantTitles("a host's first day", oneNew)
		fx.wait(day)
		fx.line("error", "on the host a day later", enrolled)
		fx.wait(time.Minute)
		fx.wantTitles("the day after", oneNew)
	})
}

func TestMuted(t *testing.T) {
	learned(t, func(_ *testing.T, fx *fixture) {
		id := fx.line("error", "muted at once", long)
		fx.mute(id, true)
		fx.wait(time.Hour)
		fx.mute(id, false)
		fx.wait(time.Hour)
		fx.wantTitles("muted before the pass, unmuted later")
	})
}

func TestManyPatterns(t *testing.T) {
	learned(t, func(t *testing.T, fx *fixture) {
		for i := range maxListed + 2 {
			fx.line("error", fmt.Sprintf("kind %c", 'a'+i), long)
		}
		fx.wait(time.Minute)
		if len(fx.sent) != 1 {
			t.Fatalf("%d messages, want 1", len(fx.sent))
		}
		m := fx.sent[0]
		if m.Title != "Smaug: 12 new problems" || strings.Count(m.Body, "flow · error · kind ") != maxListed ||
			!strings.HasSuffix(m.Body, "\n\nand 2 more\nhttps://logs.example.com/") {
			t.Errorf("sent %q\n%s", m.Title, m.Body)
		}
		fx.sent = nil
		fx.wait(time.Hour)
		fx.wantTitles("the ones only counted are announced too")
	})
}

func TestSendFails(t *testing.T) {
	learned(t, func(_ *testing.T, fx *fixture) {
		fx.channels = down
		fx.line("error", "a", long)
		fx.wait(5 * time.Minute)
		fx.wantLogged("five passes without a channel", 1, 0)
		fx.restart()
		fx.wait(5 * time.Minute)
		fx.wantLogged("after a restart", 1, 0)
		fx.line("error", "b", long)
		fx.channels = up
		fx.wait(5 * time.Minute)
		fx.wantTitles("once the channel is back", "Smaug: 2 new problems")
		fx.wantLogged("once the channel is back", 0, 1)

		// One of two channels took it.
		fx.channels = half
		fx.line("error", "c", long)
		fx.wait(5 * time.Minute)
		fx.line("error", "d", long)
		fx.wait(5 * time.Minute)
		fx.wantTitles("on some channels", oneNew, oneNew)
		fx.wantLogged("on some channels", 1, 0)
	})
}

// A service's error may quote the channel's URL. API tokens read the hub's log.
func TestSendFails_noLeak(t *testing.T) {
	learned(t, func(t *testing.T, fx *fixture) {
		fx.channels = []error{errors.New(`Post "https://ntfy.example.com/s3cret?auth=t0ken": status 403`),
			errors.New(`Post "https://push.example.com/s3cret": context deadline exceeded`)}
		fx.line("error", "a", long)
		fx.wait(time.Minute)
		out := fx.logged.String()
		if want := `"channel 1 (smtp): refused; channel 2 (smtp): timeout"`; !strings.Contains(out, want) {
			t.Errorf("logged %s, want %s", out, want)
		}
		for _, secret := range []string{"s3cret", "t0ken", "example.com", "403"} {
			if strings.Contains(out, secret) {
				t.Errorf("the log holds %q: %s", secret, out)
			}
		}
	})
}

func TestFailureClass(t *testing.T) {
	refused := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
	for want, errs := range map[string][]error{
		"timeout": {context.DeadlineExceeded, fmt.Errorf("x: %w", &net.DNSError{IsTimeout: true}),
			errors.New("cancelled: context deadline exceeded"), errors.New("timed out after 45s")}, // as notify words them
		"unreachable": {refused, errors.New(refused.Error()), errors.New("dial tcp: lookup x: no such host")},
		"refused":     {errors.New("status 401"), errors.New("")},
	} {
		if i := slices.IndexFunc(errs, func(err error) bool { return FailureClass(err) != want }); i >= 0 {
			t.Errorf("FailureClass(%q) = %s, want %s", errs[i], FailureClass(errs[i]), want)
		}
	}
}

// Every try is reported once, with what each channel made of it.
func TestNotified(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fx := &fixture{t: t, path: filepath.Join(t.TempDir(), "app.db")}
		st, err := store.Open(t.Context(), fx.path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = st.Close() }()
		n, err := New(t.Context(), st, nil, fx, "", slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatal(err)
		}
		var got [][2]int
		n.Notified = func(sent, failed int) { got = append(got, [2]int{sent, failed}) }
		say := func(count int) {
			n.say(t.Context(), "x", count, func() notify.Message { return notify.Message{} },
				func(context.Context) error { return nil })
		}
		fx.channels = half
		say(0)
		say(1)
		fx.channels = down
		say(1)
		say(1) // has to wait
		time.Sleep(interval)
		fx.channels = up
		say(1)
		if want := [][2]int{{1, 1}, {0, 1}, {1, 0}}; !slices.Equal(got, want) {
			t.Errorf("reported %v, want %v", got, want)
		}
	})
}

// With the channel down the sends get rare, and so do the counts of a whole day's lines they need.
func TestSendFails_backsOff(t *testing.T) {
	learned(t, func(t *testing.T, fx *fixture) {
		fx.wait(time.Minute) // the first reminder is due, with nothing to say
		for _, round := range []string{"first", "after a success"} {
			fx.tried, fx.counted, fx.channels = nil, 0, down
			fx.line("error", round, long)
			begun := time.Now()
			fx.wait(5 * time.Hour)
			var got []int
			for _, at := range fx.tried {
				got = append(got, int(at.Sub(begun).Minutes()))
			}
			if want := []int{1, 2, 4, 8, 16, 32, 64, 124, 184, 244}; !slices.Equal(got, want) {
				t.Errorf("%s: sends at minute %v, want %v", round, got, want)
			}
			if fx.counted != len(fx.tried) {
				t.Errorf("%s: %d counts for %d sends", round, fx.counted, len(fx.tried))
			}
			fx.channels = up
			fx.wait(time.Hour)
			fx.wantTitles(round, oneNew)
		}
	})
}

// The end of the hub does not wait for a channel that hangs. What another one took is not sent again, what was still to
// be said is, by the next run.
func TestSendFails_stopping(t *testing.T) {
	learned(t, func(t *testing.T, fx *fixture) {
		fx.addHost("web1")
		fx.addHost("web2")
		fx.hello("web2")
		fx.wait(5 * time.Minute)
		fx.hello("web1")
		fx.wait(9 * time.Minute)
		fx.wantTitles("before", "Smaug: host web2 is silent")
		fx.hello("web2")
		fx.tried = nil
		fx.line("error", "a", long)
		fx.channels = []error{errHangs, nil}
		fx.wait(time.Minute)
		if len(fx.tried) != 1 {
			t.Fatalf("%d sends, want one that hangs", len(fx.tried))
		}
		stopped := time.Now()
		fx.stop()
		if took := time.Since(stopped); took != 0 {
			t.Errorf("the end took %v", took)
		}
		fx.wantTitles("stopped while sending", "Smaug: host web1 is silent")
		fx.channels = up
		fx.start()
		fx.wait(5 * time.Minute)
		fx.wantTitles("after the restart", "Smaug: host web2 is back", oneNew)
	})
}

// A message that got through ends the wait of all others.
func TestSendFails_anotherStep(t *testing.T) {
	learned(t, func(_ *testing.T, fx *fixture) {
		fx.addHost("web1")
		fx.channels = down
		fx.line("error", "a", long)
		fx.wait(3*time.Hour + 5*time.Minute) // the last try a minute ago
		fx.hello("web1")
		fx.channels = up
		fx.wait(10 * time.Minute)
		fx.wantTitles("channel back", "Smaug: host web1 is silent", oneNew)
	})
}

// A failure that became moot, the pattern is muted, does not swallow the warning about the next one.
func TestSendFails_moot(t *testing.T) {
	learned(t, func(_ *testing.T, fx *fixture) {
		fx.channels = down
		for _, template := range []string{"a", "b"} {
			id := fx.line("error", template, long)
			fx.wait(3 * time.Minute)
			fx.mute(id, true)
			fx.wait(3 * time.Minute)
			fx.wantLogged("pattern "+template, 1, 0)
		}
	})
}

// A database that does not take what was sent must not repeat the message every minute.
func TestSaveFails(t *testing.T) {
	learned(t, func(t *testing.T, fx *fixture) {
		db, err := sql.Open("sqlite3", sqlitex.DSN(fx.path))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()
		exec := func(query string) {
			t.Helper()
			if _, err := db.ExecContext(t.Context(), query); err != nil {
				t.Fatal(err)
			}
		}
		exec(`CREATE TRIGGER full BEFORE UPDATE ON pattern BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
		fx.line("error", "a", long)
		fx.wait(10 * time.Minute)
		fx.wantTitles("while the database is read-only", oneNew)
		fx.wantLogged("while the database is read-only", 1, 0)
		exec(`DROP TRIGGER full`)
		fx.line("error", "b", long)
		fx.wait(10 * time.Minute)
		fx.wantTitles("afterwards", oneNew)
		fx.wantLogged("afterwards", 0, 1)
	})
}

func TestReminder(t *testing.T) {
	learned(t, func(t *testing.T, fx *fixture) {
		ids := []string{fx.line("error", "goes on", long), fx.line("error", "goes on more", long), fx.line("error", "over", long),
			fx.line("error", "muted later", long)}
		fx.wait(time.Minute)
		fx.wantTitles("new", "Smaug: 4 new problems")
		fx.mute(ids[3], true)
		before, after := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
		fx.counts = []logdb.PatternCount{{ID: ids[0], Count: 1, Last: after}, {ID: ids[1], Count: 7, Last: after},
			{ID: ids[2], Count: 3, Last: before}, {ID: ids[3], Count: 9, Last: after}}

		fx.wait(day - 2*time.Minute)
		fx.wantTitles("within the first day")
		fx.wait(time.Minute)
		if len(fx.sent) != 1 || fx.sent[0].Severity != notify.Normal || fx.sent[0].Title != "Smaug: 2 problems go on" {
			t.Fatalf("reminder = %+v", fx.sent)
		}
		body := fx.sent[0].Body
		if more, one := strings.Index(body, "goes on more (7 lines)"), strings.Index(body, "goes on (1 line)"); more < 0 || one < more ||
			strings.Contains(body, "over") || strings.Contains(body, "muted later") {
			t.Errorf("reminder says\n%s", body)
		}
		fx.sent = nil

		fx.restart()
		counted := fx.counted
		fx.wait(day - time.Minute)
		fx.wantTitles("within the next day, after a restart")
		if fx.counted != counted {
			t.Errorf("%d counts of the whole day's lines with nothing due", fx.counted-counted)
		}
		fx.mute(ids[0], true)
		fx.counts[1].Last = time.Now()
		fx.wait(time.Minute)
		fx.wantTitles("a day later", "Smaug: 1 problem goes on")
		fx.mute(ids[1], true)
		fx.wait(3 * day)
		fx.wantTitles("all muted")
	})
}

// Without the log store the patterns' own last lines decide. Either way the day is done with one count, a scan of the
// whole day's lines.
func TestReminder_countFails(t *testing.T) {
	learned(t, func(t *testing.T, fx *fixture) {
		id := fx.line("error", "goes on", long)
		fx.line("error", "over", long)
		fx.wait(time.Minute)
		fx.wantTitles("new", "Smaug: 2 new problems")
		fx.wait(time.Hour)
		fx.line("error", "goes on", long)
		if err := fx.patterns.Flush(t.Context()); err != nil {
			t.Fatal(err)
		}
		fx.wantLogged("before", 0, 0)

		fx.countErr, fx.counted = errors.New("log store down"), 0
		fx.wait(day - time.Hour)
		if want := "In the last 24 hours, ignore a problem to stop this:\n\nflow · error · goes on\nhttps://logs.example.com/?problem=" +
			id; len(fx.sent) != 1 || fx.sent[0].Title != "Smaug: 1 problem goes on" || !strings.HasPrefix(fx.sent[0].Body, want) {
			t.Errorf("with a find: sent %+v, want\n%s", fx.sent, want)
		}
		fx.sent = nil
		fx.wait(day - 2*time.Minute)
		fx.wantTitles("the rest of that day")
		if fx.counted != 1 {
			t.Errorf("with a find: %d counts, want 1", fx.counted)
		}

		// By the next reminder the last line is over a day old.
		fx.counted = 0
		fx.wait(day)
		fx.wantTitles("without a find")
		if fx.counted != 1 {
			t.Errorf("without a find: %d counts, want 1", fx.counted)
		}
		fx.wantLogged("whole time", 1, 0)
	})
}

// A hub that ends while it counts has not looked: the next run does.
func TestReminder_stoppedWhileCounting(t *testing.T) {
	learned(t, func(t *testing.T, fx *fixture) {
		id := fx.line("error", "goes on", long)
		fx.wait(time.Minute)
		fx.wantTitles("new", oneNew)
		fx.counts = []logdb.PatternCount{{ID: id, Count: 2, Last: time.Now().Add(time.Hour)}}
		fx.countErr, fx.counted = errHangs, 0
		fx.wait(day - time.Minute)
		if fx.counted != 1 {
			t.Fatalf("%d counts, want one that hangs", fx.counted)
		}
		fx.stop()
		fx.countErr = nil
		fx.start()
		fx.wait(time.Minute)
		fx.wantTitles("after the restart", "Smaug: 1 problem goes on")
	})
}

func TestReminder_sendFails(t *testing.T) {
	learned(t, func(_ *testing.T, fx *fixture) {
		id := fx.line("error", "goes on", long)
		fx.wait(time.Minute)
		fx.wantTitles("new", oneNew)
		fx.counts = []logdb.PatternCount{{ID: id, Count: 2, Last: time.Now().Add(time.Second)}}
		fx.channels = down
		fx.wait(day)
		fx.wantLogged("a failed reminder", 1, 0)
		fx.channels = up
		fx.wait(3 * time.Minute)
		fx.wantTitles("the reminder comes late", "Smaug: 1 problem goes on")
	})
}

func (fx *fixture) addHost(name string) {
	fx.t.Helper()
	if err := fx.st.AddHost(fx.t.Context(), name, []byte(name), time.Now()); err != nil {
		fx.t.Fatal(err)
	}
}

func (fx *fixture) hello(name string) {
	fx.t.Helper()
	h, ok, err := fx.st.HostByToken(fx.t.Context(), []byte(name))
	if err != nil || !ok {
		fx.t.Fatalf("host %s: %v, %v", name, ok, err)
	}
	if err := fx.st.PutHello(fx.t.Context(), h.ID, store.Hello{}, time.Now()); err != nil {
		fx.t.Fatal(err)
	}
}

func TestSilentHost(t *testing.T) {
	run(t, func(t *testing.T, fx *fixture) {
		fx.addHost("web1")
		fx.addHost("web2")
		fx.addHost("never")
		fx.hello("web1")
		fx.hello("web2")
		fx.wait(9 * time.Minute)
		fx.hello("web2")
		fx.wantTitles("before the ten minutes are over")
		fx.wait(time.Minute)
		if len(fx.sent) != 1 || fx.sent[0] != (notify.Message{Title: "Smaug: host web1 is silent", Severity: notify.High,
			Body: "web1: nothing heard from its agent since 2000-01-01 00:00 UTC"}) {
			t.Errorf("sent %+v", fx.sent)
		}
		fx.sent = nil
		fx.restart()
		fx.wait(8 * time.Minute)
		fx.wantTitles("still silent, web2 not yet, after a restart")
		fx.hello("web1")
		fx.wait(time.Minute)
		if len(fx.sent) != 1 || fx.sent[0] != (notify.Message{Title: "Smaug: host web1 is back", Severity: notify.Normal,
			Body: "web1: its agent reports again"}) {
			t.Errorf("sent %+v", fx.sent)
		}
		fx.sent = nil
		fx.wait(time.Minute)
		fx.wantTitles("web2 now", "Smaug: host web2 is silent")
		if err := fx.st.DeleteHost(t.Context(), "web2"); err != nil {
			t.Fatal(err)
		}
		fx.wait(7 * time.Minute)
		fx.wantTitles("removed")
		fx.wantLogged("whole time", 0, 0)
	})
}

func (fx *fixture) setIntermittent(name string, on bool) {
	fx.t.Helper()
	if err := fx.st.SetHostIntermittent(fx.t.Context(), name, on); err != nil {
		fx.t.Fatal(err)
	}
}

// A host that is not always on may be silent, until the owner takes that back.
func TestSilentHost_intermittent(t *testing.T) {
	run(t, func(_ *testing.T, fx *fixture) {
		fx.addHost("nas")
		fx.addHost("web1")
		fx.hello("nas")
		fx.hello("web1")
		fx.setIntermittent("nas", true)
		fx.wait(10 * time.Minute)
		fx.wantTitles("both quiet", "Smaug: host web1 is silent")
		fx.setIntermittent("nas", false)
		fx.wait(time.Minute)
		fx.wantTitles("no longer marked", "Smaug: host nas is silent")
	})
}

// The message about its silence was under way when the host was marked: its return is not announced all the same.
func TestSilentHost_intermittentLeftover(t *testing.T) {
	run(t, func(t *testing.T, fx *fixture) {
		silentSince := func() *time.Time {
			t.Helper()
			h, ok, err := fx.st.HostByToken(t.Context(), []byte("nas"))
			if err != nil || !ok {
				t.Fatalf("HostByToken = %v, %v", ok, err)
			}
			return h.SilentNotifiedAt
		}
		fx.addHost("nas")
		fx.hello("nas")
		fx.setIntermittent("nas", true)
		h, _, err := fx.st.HostByToken(t.Context(), []byte("nas"))
		if err != nil {
			t.Fatal(err)
		}
		at := time.Now()
		if err := fx.st.SetSilentNotified(t.Context(), h.ID, &at); err != nil {
			t.Fatal(err)
		}
		if silentSince() == nil {
			t.Fatal("no mark to clear")
		}
		fx.wait(time.Minute)
		fx.wantTitles("back")
		if got := silentSince(); got != nil {
			t.Errorf("silence still announced at %v", got)
		}
		fx.wantLogged("whole time", 0, 0)
	})
}

// The hosts could not report to a hub that was down.
func TestSilentHost_hubWasDown(t *testing.T) {
	run(t, func(_ *testing.T, fx *fixture) {
		fx.addHost("web1")
		fx.addHost("web2")
		fx.hello("web1")
		fx.hello("web2")
		fx.stop()
		time.Sleep(time.Hour)
		fx.start()
		fx.wait(9 * time.Minute)
		fx.wantTitles("just started")
		fx.hello("web1")
		fx.wait(time.Minute)
		fx.wantTitles("ten minutes later", "Smaug: host web2 is silent")
	})
}

// Whose silence nobody heard of, of its return nobody hears either.
func TestSilentHost_notAnnounced(t *testing.T) {
	run(t, func(_ *testing.T, fx *fixture) {
		fx.addHost("web1")
		fx.hello("web1")
		fx.channels = down
		fx.wait(15 * time.Minute)
		fx.hello("web1")
		fx.channels = up
		fx.wait(5 * time.Minute)
		fx.wantTitles("back before the channel")
	})
}

// While the database takes no hellos nobody's silence is known, nor right after.
func TestSilentHost_helloFailed(t *testing.T) {
	run(t, func(_ *testing.T, fx *fixture) {
		fx.addHost("web1")
		fx.addHost("web2")
		fx.hello("web1")
		fx.hello("web2")
		for range 30 {
			fx.wait(time.Minute)
			fx.n.HelloFailed()
		}
		fx.wait(9 * time.Minute)
		fx.hello("web1")
		fx.wantTitles("just writable again")
		fx.wait(time.Minute)
		fx.wantTitles("ten minutes later", "Smaug: host web2 is silent")
	})
}

func TestMessages(t *testing.T) {
	seen := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	hosts := []store.Host{{Name: "web1", LastSeen: &seen}, {Name: "web2", LastSeen: &seen}}
	if m := silentMessage(hosts); m.Title != "Smaug: 2 hosts are silent" || strings.Count(m.Body, "since 2026-01-02 03:04 UTC") != 2 {
		t.Errorf("silent = %+v", m)
	}
	if m := backMessage(hosts); m.Title != "Smaug: 2 hosts are back" || strings.Count(m.Body, "\n") != 1 {
		t.Errorf("back = %+v", m)
	}

	// However much there is to say, no service finds it too long.
	many, names := make([]finding, 50), make([]store.Host, 50)
	for i := range many {
		many[i] = finding{store.Pattern{ID: strings.Repeat("f", 16), App: strings.Repeat("a", maxApp), Level: "error",
			Template: strings.Repeat("@", 2*maxTemplate)}, 1234567}
		names[i] = store.Host{Name: strings.Repeat("h", 63), LastSeen: &seen}
	}
	for _, m := range []notify.Message{newMessage(many, "https://logs.example.com"), reminderMessage(many, "https://logs.example.com"),
		newMessage(many, ""), silentMessage(names), backMessage(names)} {
		listed := strings.Count(m.Body, "lines)") + strings.Count(m.Body, "hhh: ")
		if n := utf8.RuneCountInString(m.Body); n > 1024 || listed < 2 || !strings.Contains(m.Body, fmt.Sprintf("\nand %d more", 50-listed)) {
			t.Errorf("%s: %d characters with %d listed:\n%s", m.Title, n, listed, m.Body)
		}
	}
	// One entry is there at any length.
	if m := newMessage(many, "https://"+strings.Repeat("x", maxBody)); strings.Count(m.Body, "lines)") != 1 {
		t.Errorf("with a long URL:\n%s", m.Body)
	}

	// Without a public URL no link.What an app logs stays one short line that mentions and links nothing.
	p := store.Pattern{ID: "1", App: "a\nb", Level: "error", Template: "@everyone\x1b[31m\r\nhttps://evil.example " + strings.Repeat("é", 600)}
	m := newMessage([]finding{{Pattern: p}}, "")
	if strings.ContainsAny(m.Body, "\n\r\x1b@") || strings.Contains(m.Body, "://") || !strings.HasSuffix(m.Body, "…") || len(m.Body) > 400 {
		t.Errorf("body = %q", m.Body)
	}
}
