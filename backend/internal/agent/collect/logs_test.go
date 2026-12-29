package collect

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/trick77/ship/kit/waittest"

	"github.com/trick77/smaug/internal/agentwire"
)

// The recorded streams under testdata, both from Docker 29.10 with the json-file driver, taken with
// `curl --unix-socket … '/containers/<name>/logs?stdout=1&stderr=1&timestamps=1&follow=0'` off a container of
// `docker run [-t] --log-driver json-file busybox:1.37 sh -c '…'` with this script:
//
//	echo out-1; sleep 0.2; echo err-1 >&2; sleep 0.2; echo; head -c 20000 /dev/zero | tr "\0" x; echo END; sleep 0.2;
//	printf "a\nb\nc\n"; sleep 0.2; printf "no newline"
//
// framed.bin is without -t, tty.bin with it. The local driver answers the same way.

const cid = "c1"

// base is a whole second.
var base = time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)

// at is base plus ns nanoseconds.
func at(ns int) time.Time { return base.Add(time.Duration(ns)) }

// msg is one message of the fake runtime.
type msg struct {
	ts     time.Time
	stream byte
	text   string // with its line end, if it has one
}

func (m msg) stamped() string {
	return m.ts.Format("2006-01-02T15:04:05.000000000Z07:00") + " " + m.text
}

func frame(stream byte, payload string) []byte {
	b := []byte{stream, 0, 0, 0, 0, 0, 0, 0}
	binary.BigEndian.PutUint32(b[4:], uint32(len(payload))) //nolint:gosec // G115: test payloads are small
	return append(b, payload...)
}

// container serves cid's inspect answer and hands its logs requests to logs.
func container(t *testing.T, tty bool, logs http.HandlerFunc) *Runtime {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /containers/"+cid+"/json", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"Id":%q,"Config":{"Tty":%t}}`, cid, tty)
	})
	mux.HandleFunc("GET /containers/"+cid+"/logs", logs)
	return New(socket(t, mux))
}

// serving answers a logs request with body.
func serving(t *testing.T, tty bool, body []byte) *Runtime {
	t.Helper()
	return container(t, tty, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) })
}

// logOf serves msgs and honours since the way Docker does: exact, inclusive, everything from the first match on.
func logOf(t *testing.T, tty bool, msgs []msg) *Runtime {
	t.Helper()
	return container(t, tty, func(w http.ResponseWriter, req *http.Request) {
		var since time.Time
		if s := req.URL.Query().Get("since"); s != "" {
			sec, frac, _ := strings.Cut(s, ".")
			secs, err := strconv.ParseInt(sec, 10, 64)
			nanos, _ := strconv.ParseInt((frac + "000000000")[:9], 10, 64)
			if err != nil {
				http.Error(w, "bad since", http.StatusBadRequest)
				return
			}
			since = time.Unix(secs, nanos)
		}
		found := false
		for _, m := range msgs {
			if found = found || !m.ts.Before(since); !found {
				continue
			}
			if tty {
				_, _ = w.Write([]byte(m.stamped()))
			} else {
				_, _ = w.Write(frame(m.stream, m.stamped()))
			}
		}
	})
}

// read collects what Logs emits.
func read(t *testing.T, r *Runtime, opt LogOptions) ([]agentwire.Line, error) {
	t.Helper()
	var lines []agentwire.Line
	err := r.Logs(waittest.Context(t), cid, opt, func(l agentwire.Line) error {
		lines = append(lines, l)
		return nil
	})
	return lines, err
}

func mustRead(t *testing.T, r *Runtime, opt LogOptions) []agentwire.Line {
	t.Helper()
	lines, err := read(t, r, opt)
	if err != nil {
		t.Fatalf("Logs: %v", err)
	}
	return lines
}

// brief renders lines with short texts, for diffs one can read.
func brief(lines []agentwire.Line) string {
	var b strings.Builder
	for _, l := range lines {
		text := strconv.Quote(l.Text)
		if len(l.Text) > 40 {
			text = fmt.Sprintf("%q… %d bytes", l.Text[:8], len(l.Text))
		}
		_, _ = fmt.Fprintf(&b, "%s #%d %s %s\n", l.TS.Format("05.000000000"), l.N, l.Stream, text)
	}
	return b.String()
}

func wantLines(t *testing.T, what string, got, want []agentwire.Line) {
	t.Helper()
	if len(got) != len(want) || len(got) > 0 && !reflect.DeepEqual(got, want) {
		t.Errorf("%s: got\n%swant\n%s", what, brief(got), brief(want))
	}
}

func line(ns, n int, stream, text string) agentwire.Line {
	return agentwire.Line{TS: at(ns), N: n, Stream: stream, Text: text}
}

const (
	out    = agentwire.StreamStdout
	errOut = agentwire.StreamStderr
)

func TestLogs_framed(t *testing.T) {
	got := mustRead(t, logOf(t, false, []msg{
		{at(1), 1, "one\n"}, {at(2), 2, "two\r\n"}, {at(2), 1, "same time\n"}, {at(2), 1, "\n"},
		{at(3), 1, "a\nb \r\r\n"}, {at(1), 2, "late\n"}, {at(4), 1, ""}, {at(5), 1, "no newline"},
	}), LogOptions{})
	wantLines(t, "framed", got, []agentwire.Line{
		line(1, 0, out, "one"), line(2, 0, errOut, "two"), line(2, 0, out, "same time"), line(2, 1, out, ""),
		line(3, 0, out, "a\nb \r"), line(1, 0, errOut, "late"), line(4, 0, out, ""), line(5, 0, out, "no newline"),
	})
}

func TestLogs_tty(t *testing.T) {
	piece := strings.Repeat("x", runtimePiece)
	got := mustRead(t, logOf(t, true, []msg{
		{at(1), 1, "one\r\n"}, {at(1), 1, "\r\n"}, {at(2), 1, piece}, {at(2), 1, piece}, {at(2), 1, "end\r\n"},
		// One piece long to the byte, once with the line end in the same message, once with another line behind it.
		{at(3), 1, piece + "\r\n"}, {at(4), 1, "two words\n"}, {at(5), 1, "no newline"},
	}), LogOptions{})
	wantLines(t, "tty", got, []agentwire.Line{
		line(1, 0, out, "one"), line(1, 1, out, ""), line(2, 0, out, piece), line(2, 1, out, piece),
		line(2, 2, out, "end"), line(3, 0, out, piece), line(4, 0, out, "two words"), line(5, 0, out, "no newline"),
	})
}

func TestLogs_recorded(t *testing.T) {
	x := func(n int) string { return strings.Repeat("x", n) }
	for file, stderr := range map[string]string{"framed.bin": errOut, "tty.bin": out} {
		body, rerr := os.ReadFile(filepath.Join("testdata", file)) //nolint:gosec // G304: a fixed test file
		if rerr != nil {
			t.Fatal(rerr)
		}
		got := mustRead(t, serving(t, file == "tty.bin", body), LogOptions{})
		want := []struct {
			n            int
			stream, text string
		}{{0, out, "out-1"}, {0, stderr, "err-1"}, {0, out, ""}, {0, out, x(runtimePiece)},
			{1, out, x(20000-runtimePiece) + "END"}, {0, out, "a"}, {0, out, "b"}, {0, out, "c"}, {0, out, "no newline"}}
		if len(got) != len(want) {
			t.Fatalf("%s: %d lines, want %d:\n%s", file, len(got), len(want), brief(got))
		}
		for i, w := range want {
			if g := got[i]; g.N != w.n || g.Stream != w.stream || g.Text != w.text || g.TS.Year() != 2026 {
				t.Errorf("%s: line %d is\n%swant #%d %s, %d bytes", file, i, brief(got[i:i+1]), w.n, w.stream, len(w.text))
			}
		}
		if !got[3].TS.Equal(got[4].TS) {
			t.Errorf("%s: the pieces of one line have %s and %s", file, got[3].TS, got[4].TS)
		}
	}
}

func TestLogs_cutsLongLines(t *testing.T) {
	const limit = agentwire.MaxLineBytes
	for name, text := range map[string]string{
		"full to the byte":       strings.Repeat("x", limit),
		"one over":               strings.Repeat("x", limit+1),
		"two full":               strings.Repeat("x", 2*limit),
		"rune across the limit":  strings.Repeat("x", limit-1) + "äöü",
		"rune across the buffer": "x" + strings.Repeat("€", readBuffer),
		"over 1 MiB":             strings.Repeat("0123456789äöü€𝄞", 90_000),
	} {
		for _, tty := range []bool{false, true} {
			got := mustRead(t, logOf(t, tty, []msg{{at(1), 1, text + "\r\n"}, {at(1), 1, "next\n"}}), LogOptions{})
			var all strings.Builder
			for i, l := range got[:len(got)-1] {
				if l.N != i || !l.TS.Equal(at(1)) || l.Stream != out || !utf8.ValidString(l.Text) || len(l.Text) > limit ||
					i < len(got)-2 && len(l.Text) <= limit-utf8.UTFMax {
					t.Errorf("%s, tty %t: line %d is %s", name, tty, i, brief(got[i:i+1]))
				}
				all.WriteString(l.Text)
			}
			if all.String() != text {
				t.Errorf("%s, tty %t: %d bytes came back of %d", name, tty, all.Len(), len(text))
			}
			if last := got[len(got)-1]; last.Text != "next" || last.N != len(got)-1 {
				t.Errorf("%s, tty %t: the next line is %s", name, tty, brief(got[len(got)-1:]))
			}
		}
	}
}

func TestLogs_invalidUTF8(t *testing.T) {
	got := mustRead(t, logOf(t, false, []msg{
		{at(1), 1, "a\xffb\n"}, {at(2), 1, "cut rune \xe2\x82\n"},
		// Replacing makes the text longer: the limit counts afterwards.
		{at(3), 1, strings.Repeat("\xff", agentwire.MaxLineBytes) + "\n"},
	}), LogOptions{})
	const per = agentwire.MaxLineBytes / 3
	full := strings.Repeat("\uFFFD", per)
	wantLines(t, "invalid UTF-8", got, []agentwire.Line{
		line(1, 0, out, "a\uFFFDb"), line(2, 0, out, "cut rune \uFFFD\uFFFD"),
		line(3, 0, out, full), line(3, 1, out, full), line(3, 2, out, full), line(3, 3, out, "\uFFFD"),
	})
}

// ASCII is looked at eight bytes at a time: what ends the prefix must be found at every place in such a word.
func TestValidPrefix(t *testing.T) {
	for _, tc := range []struct {
		tail string
		n    int // bytes of tail in the prefix
	}{
		{"", 0}, {"ä", 2}, {"€", 3}, {"𝄞", 4}, {"\uFFFD", 3}, {"ä€𝄞 and more ASCII ä", 27}, {"\xff", 0}, {"\x80ascii ascii", 0},
		{"\xe2\x82", 0}, {"\xf0\x9d\x84", 0}, {"\xc3ascii ascii", 0}, {"\xed\xa0\x80", 0}, {"ä\xffä", 2}, {"€ ascii ascii\xc3", 15},
	} {
		for ascii := range 25 {
			if got := validPrefix([]byte(strings.Repeat("x", ascii) + tc.tail)); got != ascii+tc.n {
				t.Errorf("%d ASCII bytes and %q: %d, want %d", ascii, tc.tail, got, ascii+tc.n)
			}
		}
	}
}

// A resume at any line gives exactly the rest of the uninterrupted read.
func TestLogs_resume(t *testing.T) {
	long := strings.Repeat("y", agentwire.MaxLineBytes+10)
	msgs := []msg{{at(-1), 1, "before\n"}, {at(0), 1, "on the second\n"}, {at(0), 1, "again\n"}, {at(7), 1, "a\n"},
		{at(7), 1, "b\n"}, {at(7), 1, "\n"}, {at(7), 1, long + "\n"}, {at(7), 1, "c\n"},
		{at(3_000_000_000), 1, "d\n"}, {at(3_000_000_000), 1, "e\n"}}
	for _, tty := range []bool{false, true} {
		r := logOf(t, tty, msgs)
		all := mustRead(t, r, LogOptions{})
		if len(all) != len(msgs)+1 {
			t.Fatalf("tty %t: %d lines, want %d:\n%s", tty, len(all), len(msgs)+1, brief(all))
		}
		for i, l := range all {
			got := mustRead(t, r, LogOptions{After: agentwire.StreamCursors{Stdout: l.Pos()}, Since: at(1 << 40)})
			wantLines(t, fmt.Sprintf("tty %t, after line %d", tty, i), got, all[i+1:])
		}
	}
}

// stderr lags behind stdout in the runtime's order. Nothing is lost: not on an uninterrupted read, and not on a resume
// from the cursors as they are after any line.
func TestLogs_resumeInterleaved(t *testing.T) {
	const sec = 1_000_000_000
	long := strings.Repeat("y", agentwire.MaxLineBytes+10)
	window := int(reorderWindow)
	msgs := []msg{
		{at(-3 * window), 1, "old\n"}, {at(-3 * window), 2, "old\n"},
		{at(5), 1, "a\n"}, {at(9), 1, "b\n"}, {at(9), 1, "c\n"}, {at(3), 2, "late\n"}, {at(5), 2, "equal across\n"},
		{at(5), 2, "equal within\n"}, {at(9), 1, "d\n"}, {at(9), 2, long + "\n"}, {at(9), 2, "\n"},
		{at(sec + 5), 1, "next second\n"}, {at(sec - 5), 2, "second before\n"},
		// As late as the window covers: the request starts on the whole second of it.
		{at(window + sec + 7), 1, "far ahead\n"}, {at(sec), 2, "still found\n"}, {at(sec), 2, "and this\n"},
		{at(3 * window), 2, "stderr leads\n"}, {at(2*window + sec), 1, "stdout lags\n"}, {at(3 * window), 1, "end\n"},
	}
	r := logOf(t, false, msgs)
	all := mustRead(t, r, LogOptions{})
	if len(all) != len(msgs)+1 { // the long one is two
		t.Fatalf("%d lines, want %d:\n%s", len(all), len(msgs)+1, brief(all))
	}
	var after agentwire.StreamCursors
	for i, l := range all {
		if !after.Of(l.Stream).Less(l.Pos()) {
			t.Errorf("line %d is not above its stream's cursor: %s", i, brief(all[i:i+1]))
		}
		after.Set(l.Stream, l.Pos())
		wantLines(t, fmt.Sprintf("after line %d", i), mustRead(t, r, LogOptions{After: after}), all[i+1:])
	}
}

// With one cursor set, everything the window holds of the other stream is new.
func TestLogs_resumeOneCursor(t *testing.T) {
	r := logOf(t, false, []msg{{at(5), 1, "a\n"}, {at(6), 2, "b\n"}, {at(5), 2, "c\n"}, {at(7), 1, "d\n"}})
	all := mustRead(t, r, LogOptions{})
	for name, tc := range map[string]struct {
		after agentwire.StreamCursors
		want  []agentwire.Line
	}{
		"stdout": {agentwire.StreamCursors{Stdout: agentwire.Cursor{TS: at(5)}}, all[1:]},
		"stderr": {agentwire.StreamCursors{Stderr: agentwire.Cursor{TS: at(6)}}, []agentwire.Line{all[0], all[3]}},
	} {
		wantLines(t, name, mustRead(t, r, LogOptions{After: tc.after}), tc.want)
	}
}

func TestLogs_query(t *testing.T) {
	sec, window := base.Unix(), int64(reorderWindow/time.Second)
	low, high := agentwire.Cursor{TS: at(-5_000_000_000)}, agentwire.Cursor{TS: at(999_999_999), N: 3}
	for name, tc := range map[string]struct {
		opt           LogOptions
		follow, since string
	}{
		"everything": {LogOptions{}, "0", ""},
		"since":      {LogOptions{Since: at(5), Follow: true}, "1", fmt.Sprintf("%d.000000005", sec)},
		"stdout only": {LogOptions{Since: at(5), After: agentwire.StreamCursors{Stdout: high}}, "0",
			strconv.FormatInt(sec-window, 10)},
		"stderr ahead": {LogOptions{Since: at(5), After: agentwire.StreamCursors{Stdout: low, Stderr: high}}, "0",
			strconv.FormatInt(sec-window, 10)},
		"after the epoch": {LogOptions{After: agentwire.StreamCursors{Stdout: agentwire.Cursor{TS: time.Unix(1, 0)}}},
			"0", ""},
	} {
		queries := make(chan url.Values, 1)
		r := container(t, false, func(_ http.ResponseWriter, req *http.Request) { queries <- req.URL.Query() })
		mustRead(t, r, tc.opt)
		want := url.Values{"stdout": {"1"}, "stderr": {"1"}, "timestamps": {"1"}, "follow": {tc.follow}}
		if tc.since != "" {
			want.Set("since", tc.since)
		}
		if got := waittest.Recv(t, "the logs request", queries); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: query %v, want %v", name, got, want)
		}
	}
}

// follow runs Logs in the background: its lines and its result.
func follow(ctx context.Context, r *Runtime) (<-chan agentwire.Line, <-chan error) {
	lines, done := make(chan agentwire.Line, 16), make(chan error, 1)
	go func() {
		done <- r.Logs(ctx, cid, LogOptions{Follow: true}, func(l agentwire.Line) error {
			lines <- l
			return nil
		})
	}()
	return lines, done
}

func TestLogs_follow(t *testing.T) {
	for _, tty := range []bool{false, true} {
		send := make(chan string)
		r := container(t, tty, func(w http.ResponseWriter, req *http.Request) {
			for {
				select {
				case s, ok := <-send:
					if !ok {
						return
					}
					b := []byte(s)
					if !tty {
						b = frame(1, s)
					}
					_, _ = w.Write(b)
					_ = http.NewResponseController(w).Flush()
				case <-req.Context().Done():
					return
				}
			}
		})
		lines, done := follow(waittest.Context(t), r)
		for i, text := range []string{"one", "", "three"} {
			send <- msg{ts: at(i), text: text + "\n"}.stamped()
			if got := waittest.Recv(t, "a line while the stream is open", lines); got != line(i, 0, out, text) {
				t.Errorf("tty %t: got %s", tty, brief([]agentwire.Line{got}))
			}
		}
		close(send)
		if err := waittest.Recv(t, "the end of Logs", done); err != nil {
			t.Errorf("tty %t: the container stopped: err = %v, want nil", tty, err)
		}
	}
}

func TestLogs_ctxEnds(t *testing.T) {
	// silent: like Docker, no response headers before the first line.
	for _, silent := range []bool{true, false} {
		asked := make(chan struct{}, 1)
		r := container(t, false, func(w http.ResponseWriter, req *http.Request) {
			if !silent {
				_, _ = w.Write(frame(1, msg{ts: at(1), text: "one\n"}.stamped()))
				_ = http.NewResponseController(w).Flush()
			}
			asked <- struct{}{}
			<-req.Context().Done()
		})
		ctx, cancel := context.WithCancel(waittest.Context(t))
		lines, done := follow(ctx, r)
		waittest.Recv(t, "the logs request", asked)
		if !silent {
			waittest.Recv(t, "the first line", lines)
		}
		cancel()
		if err := waittest.Recv(t, "the end of Logs", done); !errors.Is(err, context.Canceled) {
			t.Errorf("silent %t: err = %v, want ctx's", silent, err)
		}
	}
}

// Docker sends a log's headers with its first line only: a timeout there would cut off quiet containers, and never get
// through a big log. So every log request goes through the client without one.
func TestLogs_noHeaderTimeout(t *testing.T) {
	r := logOf(t, false, []msg{{at(1), 1, "one\n"}})
	for name, tc := range map[string]struct {
		hc     *http.Client
		header time.Duration
	}{"events": {r.events, headerTimeout}, "logs": {r.logs, 0}} {
		tr, ok := tc.hc.Transport.(*http.Transport)
		if !ok || tc.hc.Timeout != 0 || tr.ResponseHeaderTimeout != tc.header {
			t.Errorf("%s: total timeout %s, transport %+v", name, tc.hc.Timeout, tr)
		}
	}
	paths := make(chan string, 2)
	next := r.logs.Transport
	r.logs.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		paths <- req.URL.Path
		return next.RoundTrip(req)
	})
	for _, follow := range []bool{false, true} {
		mustRead(t, r, LogOptions{Follow: follow})
		if p := waittest.Recv(t, "a request on the client for logs", paths); !strings.HasSuffix(p, "/logs") {
			t.Errorf("follow %t: request %s", follow, p)
		}
	}
}

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// A clock set back is told once per stream and step, on a resume too as long as the cursor is not past it.
func TestLogs_clockBack(t *testing.T) {
	const sec = 1_000_000_000
	r := logOf(t, false, []msg{
		{at(9 * sec), 1, "a\n"}, {at(3 * sec), 2, "other stream\n"}, {at(9 * sec), 1, "same time\n"},
		{at(5 * sec), 1, "back\n"}, {at(6 * sec), 1, "still behind\n"}, {at(4 * sec), 1, "further back\n"},
		{at(9 * sec), 1, "at the mark\n"}, {at(10 * sec), 1, "past it\n"}, {at(8 * sec), 1, "back again\n"},
	})
	type step struct {
		stream   string
		mark, ts time.Time
	}
	first, second := step{out, at(9 * sec), at(5 * sec)}, step{out, at(10 * sec), at(8 * sec)}
	for name, tc := range map[string]struct {
		after agentwire.Cursor
		want  []step
	}{
		"from the start": {agentwire.Cursor{}, []step{first, second}},
		"at the mark":    {agentwire.Cursor{TS: at(9 * sec), N: 1}, []step{first, second}},
		"past the mark":  {agentwire.Cursor{TS: at(10 * sec)}, []step{second}},
	} {
		var got []step
		mustRead(t, r, LogOptions{After: agentwire.StreamCursors{Stdout: tc.after},
			ClockBack: func(stream string, mark, ts time.Time) { got = append(got, step{stream, mark, ts}) }})
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}

// Docker answers 409 for the log of a container it is removing (seen on 29.10), 404 once that is through, and 501 when
// the log driver does not support reading.
func TestLogs_nothingToTryAgain(t *testing.T) {
	inspect := func(status int) *Runtime {
		return New(socket(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) })))
	}
	logs := func(status int) *Runtime {
		return container(t, false, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"message":"can not get logs from container which is dead or marked for removal"}`))
		})
	}
	for name, tc := range map[string]struct {
		r                *Runtime
		gone, unreadable bool
	}{
		"inspect 404": {r: inspect(http.StatusNotFound), gone: true},
		"inspect 409": {r: inspect(http.StatusConflict), gone: true},
		"inspect 500": {r: inspect(http.StatusInternalServerError)},
		"inspect 501": {r: inspect(http.StatusNotImplemented)}, // says nothing about the log driver
		"logs 404":    {r: logs(http.StatusNotFound), gone: true},
		"logs 409":    {r: logs(http.StatusConflict), gone: true},
		"logs 500":    {r: logs(http.StatusInternalServerError)},
		"logs 501":    {r: logs(http.StatusNotImplemented), unreadable: true},
	} {
		_, err := read(t, tc.r, LogOptions{})
		if err == nil || errors.Is(err, ErrGone) != tc.gone || errors.Is(err, ErrUnreadable) != tc.unreadable {
			t.Errorf("%s: err = %v, want gone %t, unreadable %t", name, err, tc.gone, tc.unreadable)
		}
	}
}

// A container without a log is not asked for it: dockerd logs each refused request as an error.
func TestLogs_noLogDriver(t *testing.T) {
	for driver, unreadable := range map[string]bool{"none": true, "json-file": false, "": false} {
		asked := 0
		mux := http.NewServeMux()
		mux.HandleFunc("GET /containers/"+cid+"/json", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprintf(w, `{"Id":%q,"Config":{"Tty":false},"HostConfig":{"LogConfig":{"Type":%q}}}`, cid, driver)
		})
		mux.HandleFunc("GET /containers/"+cid+"/logs", func(http.ResponseWriter, *http.Request) { asked++ })
		_, err := read(t, New(socket(t, mux)), LogOptions{})
		if errors.Is(err, ErrUnreadable) != unreadable || (err != nil) != unreadable {
			t.Errorf("driver %q: err = %v, want unreadable %t", driver, err, unreadable)
		}
		if want := map[bool]int{true: 0, false: 1}[unreadable]; asked != want {
			t.Errorf("driver %q: %d log requests, want %d", driver, asked, want)
		}
		if unreadable && !strings.Contains(err.Error(), cid) {
			t.Errorf("driver %q: %v does not name the container", driver, err)
		}
	}
}

func TestLogs_emitErrorAborts(t *testing.T) {
	r := logOf(t, false, []msg{{at(1), 1, "one\n"}, {at(2), 1, "two\n"}, {at(3), 1, "three\n"}})
	full, calls := errors.New("full"), 0
	got := r.Logs(waittest.Context(t), cid, LogOptions{}, func(agentwire.Line) error {
		if calls++; calls == 2 {
			return full
		}
		return nil
	})
	if got != full || calls != 2 { //nolint:errorlint // emit's error comes back as it is
		t.Errorf("err = %v after %d calls, want emit's after 2", got, calls)
	}
}

func TestLogs_unreadableTimestamp(t *testing.T) {
	good := msg{ts: at(1), text: "one\n"}.stamped()
	junk := "Error grabbing logs: " + strings.Repeat("z", maxStamp) + "\n"
	for _, tty := range []bool{false, true} {
		var body []byte
		for _, s := range []string{good, junk, "word\n", good} {
			if tty {
				body = append(body, s...)
			} else {
				body = append(body, frame(1, s)...)
			}
		}
		wantLines(t, fmt.Sprintf("tty %t", tty), mustRead(t, serving(t, tty, body), LogOptions{}), []agentwire.Line{
			line(1, 0, out, "one"), line(1, 1, out, strings.TrimSpace(junk)), line(1, 2, out, "word"),
			line(1, 3, out, "one")})
	}
	body := slices.Concat(frame(1, good), frame(2, "first\n"), frame(2, msg{ts: at(3), text: "two\n"}.stamped()),
		frame(1, msg{ts: at(4), text: "three\n"}.stamped()), frame(2, "own\n"))
	wantLines(t, "per stream", mustRead(t, serving(t, false, body), LogOptions{}), []agentwire.Line{
		line(1, 0, out, "one"), line(1, 0, errOut, "first"), line(3, 0, errOut, "two"), line(4, 0, out, "three"),
		line(3, 1, errOut, "own")})
	if _, got := read(t, serving(t, true, []byte("word\n")), LogOptions{}); got == nil ||
		!strings.Contains(got.Error(), "without a timestamp") {
		t.Errorf("as the first message: err = %v", got)
	}
}

func TestLogs_faults(t *testing.T) {
	answer := func(status int, body string) *Runtime {
		return container(t, false, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		})
	}
	good := string(frame(1, msg{ts: at(1), text: "one\n"}.stamped()))
	for name, tc := range map[string]struct {
		r    *Runtime
		want string
	}{
		"no such container": {New(socket(t, http.NotFoundHandler())), "status 404"},
		"gone meanwhile":    {answer(http.StatusNotFound, `{"message":"No such container: c1"}`), "No such container"},
		"log driver": {answer(http.StatusNotImplemented,
			`{"message":"configured logging driver does not support reading"}`), "log driver does not support reading"},
		"cut in a header":  {answer(http.StatusOK, good+"\x01\x00"), "unexpected EOF"},
		"cut in a message": {answer(http.StatusOK, good[:len(good)-2]), "unexpected EOF"},
		"not framed":       {answer(http.StatusOK, "plain text"), "not a multiplexed stream"},
		"daemon's fault":   {answer(http.StatusOK, good+string(frame(3, "Error grabbing logs: x\n"))), "grabbing logs: x"},
		"connection lost": {container(t, true, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(msg{ts: at(1), text: "one"}.stamped()))
			_ = http.NewResponseController(w).Flush()
			panic(http.ErrAbortHandler)
		}), "unexpected EOF"},
	} {
		_, got := read(t, tc.r, LogOptions{})
		if got == nil || !strings.Contains(got.Error(), tc.r.socket) || !strings.Contains(got.Error(), cid) ||
			!strings.Contains(got.Error(), tc.want) {
			t.Errorf("%s: err = %v, want one naming socket, container and %q", name, got, tc.want)
		}
	}
}

// The pieces of a long stdout line keep counting, however many stderr lines come between them.
func TestLogs_piecesInterleaved(t *testing.T) {
	const between = 500
	var msgs []msg
	var want []agentwire.Line
	for piece := range 3 {
		msgs = append(msgs, msg{at(0), 1, "piece"})
		want = append(want, line(0, piece, out, "piece"))
		for i := range between {
			ts := 1 + piece*between + i
			msgs = append(msgs, msg{at(ts), 2, "x\n"})
			want = append(want, line(ts, 0, errOut, "x"))
		}
	}
	wantLines(t, "pieces", mustRead(t, logOf(t, false, msgs), LogOptions{}), want)
}
