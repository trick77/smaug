// Package loadtest runs the whole way of a log line in one process: a container engine's API on a unix socket, the
// agent's pipeline, the hub's HTTP API, a fake log store.
package loadtest

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/trick77/ship/kit/waittest"

	"github.com/trick77/smaug/internal/agent/client"
	"github.com/trick77/smaug/internal/agent/collect"
	"github.com/trick77/smaug/internal/agent/config"
	"github.com/trick77/smaug/internal/agent/ship"
	"github.com/trick77/smaug/internal/agentwire"
	"github.com/trick77/smaug/internal/enroll"
	"github.com/trick77/smaug/internal/httpapi"
	"github.com/trick77/smaug/internal/logdb"
	"github.com/trick77/smaug/internal/pattern"
	"github.com/trick77/smaug/internal/store"
)

func TestMain(m *testing.M) {
	slog.SetDefault(slog.New(slog.DiscardHandler)) // the migrations log there, into the benchmark's result lines
	os.Exit(m.Run())
}

type insertFunc = func(context.Context, []string, []logdb.Record) error

// newHub serves a hub with an empty database and the hosts enrolled. It returns its URL and the hosts' tokens.
func newHub(tb testing.TB, insert insertFunc, hosts ...string) (url string, tokens []string) {
	tb.Helper()
	st, err := store.Open(tb.Context(), filepath.Join(tb.TempDir(), "app.db"))
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = st.Close() })
	for _, name := range hosts {
		token, hash, err := enroll.Mint(enroll.Prefix)
		if err != nil {
			tb.Fatal(err)
		}
		if err := st.AddHost(tb.Context(), name, hash, time.Now()); err != nil {
			tb.Fatal(err)
		}
		tokens = append(tokens, token)
	}
	patterns, err := pattern.NewRegistry(tb.Context(), st, time.Now)
	if err != nil {
		tb.Fatal(err)
	}
	srv := httptest.NewServer(httpapi.New(httpapi.Deps{Log: slog.New(slog.DiscardHandler), Store: st, InsertLogs: insert,
		Patterns: patterns, Dist: fstest.MapFS{}, PingLogDB: func(context.Context) error { return nil }}))
	tb.Cleanup(srv.Close)
	return srv.URL, tokens
}

// feed is one container and its log as the engine sends it.
type feed struct {
	id, name string
	frames   []byte
}

// newFeeds builds the logs of containers that wrote perStream lines to each of their two streams.
func newFeeds(containers, perStream int) []feed {
	begun := time.Now().Add(-time.Minute)
	feeds := make([]feed, containers)
	for c := range feeds {
		f := &feeds[c]
		f.id, f.name = fmt.Sprintf("%064x", c+1), fmt.Sprintf("app-%d", c)
		for seq := range perStream {
			for i, stream := range []string{agentwire.StreamStdout, agentwire.StreamStderr} {
				ts := begun.Add(time.Duration(2*seq+i) * time.Microsecond).UTC().Format("2006-01-02T15:04:05.000000000Z07:00")
				start := len(f.frames)
				f.frames = append(f.frames, byte(1+i), 0, 0, 0, 0, 0, 0, 0)
				f.frames = fmt.Appendf(f.frames, `%s {"@timestamp":%q,"log.level":"info","message":"request %d served",`+
					`"labels":{"container":%q,"stream":%q,"seq":%d}}`+"\n", ts, ts, seq, f.name, stream, seq)
				binary.BigEndian.PutUint32(f.frames[start+4:], uint32(len(f.frames)-start-8))
			}
		}
	}
	return feeds
}

// newDockerHost serves feeds as a container engine's API and returns its socket. A log stays open after its last line;
// asked again it starts from its first one.
func newDockerHost(tb testing.TB, feeds []feed) (socket string) {
	tb.Helper()
	type listed struct {
		ID      string   `json:"Id"`
		Names   []string `json:"Names"`
		Image   string   `json:"Image"`
		State   string   `json:"State"`
		Created int64    `json:"Created"`
	}
	list := []listed{}
	byID := map[string]feed{}
	for _, f := range feeds {
		byID[f.id] = f
		list = append(list, listed{f.id, []string{"/" + f.name}, "app:1", "running", time.Now().Add(-time.Hour).Unix()})
	}
	open := func(w http.ResponseWriter, r *http.Request, body []byte) {
		_, _ = w.Write(body)
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /containers/json", func(w http.ResponseWriter, _ *http.Request) { _ = json.NewEncoder(w).Encode(list) })
	mux.HandleFunc("GET /containers/{id}/json", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `{"Id":%q,"Config":{"Tty":false}}`, r.PathValue("id"))
	})
	mux.HandleFunc("GET /containers/{id}/logs", func(w http.ResponseWriter, r *http.Request) {
		open(w, r, byID[r.PathValue("id")].frames)
	})
	mux.HandleFunc("GET /events", func(w http.ResponseWriter, r *http.Request) { open(w, r, nil) })

	dir, err := os.MkdirTemp("", "sl") // not TempDir: a socket's path is limited to some 100 bytes
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket = filepath.Join(dir, "s.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		tb.Fatal(err)
	}
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: waittest.HangGuard}
	go func() { _ = srv.Serve(ln) }()
	tb.Cleanup(func() { _ = srv.Close() })
	return socket
}

// startAgent runs the agent's pipeline from socket to hub. stop ends it and waits for that.
func startAgent(tb testing.TB, hub ship.Hub, socket string) (stop func()) {
	tb.Helper()
	p := ship.New(ship.Options{Hub: hub, Runtimes: []ship.Runtime{collect.New(socket)}, Backfill: config.DefaultBackfill,
		Buffer: config.DefaultBufferMiB << 20, Log: slog.New(slog.DiscardHandler)})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.Run(ctx)
	}()
	stop = func() {
		cancel()
		waittest.Done(tb, "the pipeline's end", done)
	}
	tb.Cleanup(stop)
	return stop
}

// eagerClient is the agent's client without the 5 s the hub asks for after a 503: the retry is tested, not the wait.
type eagerClient struct{ *client.Client }

func (c eagerClient) PostLogs(ctx context.Context, body []byte) (agentwire.BatchResult, error) {
	res, err := c.Client.PostLogs(ctx, body)
	var se *client.StatusError
	if errors.As(err, &se) && se.RetryAfter > 0 {
		se.RetryAfter = time.Millisecond
	}
	return res, err
}

const (
	loadHost       = "web1"
	loadContainers = 8
	loadPerStream  = 2500 // 40,000 lines in all, at least 8 batches
)

// streamID is one stream of one container.
type streamID struct{ container, stream string }

type lineID struct {
	streamID
	seq int
}

// ledger is a log store that remembers what it took, and fails the calls named in fail, counted from 1.
type ledger struct {
	t        *testing.T
	fail     []int
	takeFail bool // it takes a failing call's records all the same

	arrived chan struct{} // cap 1: there was another call

	mu     sync.Mutex
	calls  int
	failed int
	stored map[streamID][]int // the sequence numbers in the order they came
	count  map[lineID]int
	unsure map[lineID]int // how often taken by a call that failed
}

func newLedger(t *testing.T, takeFail bool, fail ...int) *ledger {
	return &ledger{t: t, fail: fail, takeFail: takeFail, stored: map[streamID][]int{}, count: map[lineID]int{},
		unsure: map[lineID]int{}, arrived: make(chan struct{}, 1)}
}

func (l *ledger) insert(_ context.Context, _ []string, recs []logdb.Record) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	defer func() {
		select {
		case l.arrived <- struct{}{}:
		default:
		}
	}()
	l.calls++
	fails := slices.Contains(l.fail, l.calls)
	if fails {
		l.failed++
	}
	if !fails || l.takeFail {
		for _, r := range recs {
			l.take(r, fails)
		}
	}
	if fails {
		return errors.New("told to fail")
	}
	return nil
}

func (l *ledger) take(r logdb.Record, unsure bool) {
	f := r.Fields
	id := lineID{streamID: streamID{f["labels.container"], f["labels.stream"]}}
	var err error
	if id.seq, err = strconv.Atoi(f["labels.seq"]); err != nil || f["host"] != loadHost || f["container"] != id.container ||
		f["stream"] != id.stream || r.Msg != fmt.Sprintf("request %d served", id.seq) {
		l.t.Errorf("odd record: %+v", r)
		return
	}
	l.stored[id.streamID] = append(l.stored[id.streamID], id.seq)
	l.count[id]++
	if unsure {
		l.unsure[id]++
	}
}

// complete reports whether every line was there.
func (l *ledger) complete() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.count) == 2*loadContainers*loadPerStream
}

// check compares what is stored with what the containers wrote: every line, in order, a second time only when a call
// that failed had taken it.
func (l *ledger) check(t *testing.T) {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failed != len(l.fail) {
		t.Errorf("%d of %d calls, want %d failed", l.failed, l.calls, len(l.fail))
	}
	if len(l.stored) != 2*loadContainers {
		t.Errorf("%d streams, want %d", len(l.stored), 2*loadContainers)
	}
	for of, seqs := range l.stored {
		next := 0
		for _, seq := range seqs {
			if seq > next {
				t.Errorf("%s: line %d came before line %d", of, seq, next)
				break
			}
			if seq == next {
				next++
			}
		}
		if next != loadPerStream {
			t.Errorf("%s: %d lines in order, want %d", of, next, loadPerStream)
		}
	}
	twice := 0
	for id, n := range l.count {
		if n > 1+l.unsure[id] {
			twice++
			if twice <= 5 {
				t.Errorf("%s line %d is stored %d times, %d of them by calls that failed", id.streamID, id.seq, n, l.unsure[id])
			}
		}
	}
	if twice > 5 {
		t.Errorf("%d lines stored too often in all", twice)
	}
}

// No line is lost or stored twice under load, however the log store fails; only what it took while it reported a
// failure comes again.
func TestPipeline(t *testing.T) {
	feeds := newFeeds(loadContainers, loadPerStream)
	for name, takeFail := range map[string]bool{"rejecting": false, "ambiguous": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newLedger(t, takeFail, 2, 5, 6) // 6 is the retry of 5
			url, tokens := newHub(t, l.insert, loadHost)
			stop := startAgent(t, eagerClient{client.New(url, tokens[0], "test", nil)}, newDockerHost(t, feeds))
			for !l.complete() { // guarded per batch: with -race all of them take half a minute
				waittest.Recv(t, "the next batch while lines are missing", l.arrived)
			}
			l.check(t)
			stop()
			l.check(t) // nothing came again with the last flush
		})
	}
}

// counter is a log store that counts each host's records and drops them.
type counter struct {
	want    int64 // per host
	hosts   map[string]*atomic.Int64
	missing atomic.Int64 // hosts below want
	reached chan struct{}
}

func newCounter(want int64, hosts []string) *counter {
	c := &counter{want: want, hosts: map[string]*atomic.Int64{}, reached: make(chan struct{})}
	for _, h := range hosts {
		c.hosts[h] = &atomic.Int64{}
	}
	c.missing.Store(int64(len(hosts)))
	return c
}

func (c *counter) insert(_ context.Context, _ []string, recs []logdb.Record) error {
	added := int64(len(recs)) // a call holds one host's records
	if n := c.hosts[recs[0].Fields["host"]].Add(added); n >= c.want && n-added < c.want && c.missing.Add(-1) == 0 {
		close(c.reached)
	}
	return nil
}

// BenchmarkPipeline measures from the agents' start until the store has a number of lines of every host. The logs hold
// more than that: an agent sends a partial batch only after agentwire.BatchAge, the last lines would measure the wait.
func BenchmarkPipeline(b *testing.B) {
	const surplus = 4 * agentwire.BatchLines
	for _, bc := range []struct{ hosts, lines int }{{1, 200_000}, {12, 30_000}} {
		b.Run(fmt.Sprintf("hosts=%d", bc.hosts), func(b *testing.B) {
			feeds := newFeeds(loadContainers, (bc.lines+surplus)/(2*loadContainers))
			names := make([]string, bc.hosts)
			for i := range names {
				names[i] = fmt.Sprintf("web%d", i)
			}
			var elapsed time.Duration
			lines := 0
			b.ReportAllocs()
			for b.Loop() {
				b.StopTimer()
				c := newCounter(int64(bc.lines), names)
				url, tokens := newHub(b, c.insert, names...)
				sockets := make([]string, bc.hosts)
				for i := range sockets {
					sockets[i] = newDockerHost(b, feeds)
				}
				stops := make([]func(), bc.hosts)
				b.StartTimer()
				begun := time.Now()
				for i := range stops {
					stops[i] = startAgent(b, client.New(url, tokens[i], "test", nil), sockets[i])
				}
				<-c.reached
				elapsed += time.Since(begun)
				lines += bc.hosts * bc.lines
				b.StopTimer()
				for _, stop := range stops {
					stop()
				}
				b.StartTimer()
			}
			b.ReportMetric(float64(lines)/elapsed.Seconds(), "lines/s")
		})
	}
}
