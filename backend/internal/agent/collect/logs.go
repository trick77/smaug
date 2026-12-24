package collect

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/trick77/smaug/internal/agentwire"
)

const (
	// readBuffer is the read-ahead per log reader; messages longer than it are processed in pieces.
	readBuffer = 32 << 10
	// frameHeader is the size of a multiplexed frame's header: stream type, 3 zero bytes, big-endian uint32 length.
	frameHeader = 8
	// runtimePiece is the payload size at which Docker cuts a container's line into several messages.
	runtimePiece = 16 << 10
	// maxStamp bounds the search for the space after a message's timestamp; RFC3339Nano takes at most 35 bytes.
	maxStamp = 64
	// maxStamps is how many distinct timestamps the numbering remembers.
	maxStamps = 256
	// maxFault caps the text quoted from a runtime's fault.
	maxFault = 512
)

// The stream types of a multiplexed frame.
const (
	frameStdout = 1
	frameStderr = 2
	frameSystem = 3 // the daemon's own fault while it reads the log, not a line of the container
)

// LogOptions says where to start and whether to stay.
type LogOptions struct {
	After  agentwire.Cursor // zero value: no cursor, read from Since
	Since  time.Time        // used only without After; zero = everything the runtime has
	Follow bool             // keep reading until the container stops or ctx ends
}

// Logs reads container id's log and calls emit for each line, in order. It returns nil when the stream ended (not
// following: all read; following: the container stopped), ctx's error when ctx ended, emit's error when emit failed,
// any other error for a runtime fault (the error names socket and container; a log driver without reading support,
// status 501, says so).
//
// A line's position is reproducible: its TS is the runtime's, its N counts the emitted lines with exactly this TS. What
// the runtime delivers as one message is one line, cut only above agentwire.MaxLineBytes; a line the runtime itself
// delivers in pieces stays in pieces. With After only lines above it are emitted, numbered as in the first read. A
// message without a readable timestamp counts to the previous line's TS, text untouched; as the first one it is a
// fault.
func (r *Runtime) Logs(ctx context.Context, id string, opt LogOptions, emit func(agentwire.Line) error) error {
	path := "/containers/" + url.PathEscape(id)
	var info struct {
		Config struct {
			Tty bool `json:"Tty"`
		} `json:"Config"`
	}
	if err := r.get(ctx, path+"/json", &info); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err // names the socket, and the container in its path
	}
	var emitErr error
	m := &message{after: opt.After, emit: func(l agentwire.Line) error {
		emitErr = emit(l)
		return emitErr
	}}
	err := r.readLogs(ctx, path+"/logs?"+logsQuery(opt), opt.Follow, info.Config.Tty, m)
	switch {
	case err == nil:
		return nil
	case emitErr != nil:
		return emitErr
	case ctx.Err() != nil:
		return ctx.Err()
	}
	return fmt.Errorf("socket %s: container %s: logs: %w", r.socket, id, err)
}

// logsQuery is the query of a logs request.
//
// Measured on Docker 29.10 (json-file and local, read once and followed): since is exact to the nanosecond and
// inclusive, "<seconds>" means that second's .000000000, and every line from the first match on follows. A resume
// still asks one second more than the whole second of After.TS: a runtime that rounds since or excludes the instant
// itself must not cut into After's group of equal timestamps, and what is not above After is dropped anyway.
func logsQuery(opt LogOptions) string {
	q := url.Values{"stdout": {"1"}, "stderr": {"1"}, "timestamps": {"1"}, "follow": {"0"}}
	if opt.Follow {
		q.Set("follow", "1")
	}
	switch {
	case !opt.After.TS.IsZero():
		if s := opt.After.TS.Unix() - 1; s > 0 {
			q.Set("since", strconv.FormatInt(s, 10))
		}
	case opt.Since.Unix() > 0: // a zero time lies far before the epoch
		q.Set("since", fmt.Sprintf("%d.%09d", opt.Since.Unix(), opt.Since.Nanosecond()))
	}
	return q.Encode()
}

// readLogs runs one logs request and feeds its messages to m.
func (r *Runtime) readLogs(ctx context.Context, path string, follow, tty bool, m *message) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiBase+path, nil)
	if err != nil {
		return err
	}
	hc := r.stream
	if follow {
		hc = r.follow
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return statusError(resp)
	}
	br := bufio.NewReaderSize(resp.Body, readBuffer)
	if tty {
		return readRaw(br, m)
	}
	return readFramed(br, m)
}

// statusError is the fault a non-200 answer to a stream request stands for, with the runtime's own words.
func statusError(resp *http.Response) error {
	var fault struct {
		Message string `json:"message"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&fault)
	msg := fmt.Sprintf("status %d", resp.StatusCode)
	if resp.StatusCode == http.StatusNotImplemented {
		msg += ": the log driver does not support reading"
	}
	if fault.Message != "" {
		msg += ": " + fault.Message[:min(len(fault.Message), maxFault)]
	}
	return errors.New(msg)
}

// readFramed reads Docker's multiplexed stream: one message per frame.
func readFramed(br *bufio.Reader, m *message) error {
	var head [frameHeader]byte
	for {
		if _, err := io.ReadFull(br, head[:]); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
		left := int64(binary.BigEndian.Uint32(head[4:]))
		switch head[0] {
		case frameStdout:
			m.begin(agentwire.StreamStdout)
		case frameStderr:
			m.begin(agentwire.StreamStderr)
		case frameSystem:
			text, _ := io.ReadAll(io.LimitReader(br, min(left, maxFault)))
			return fmt.Errorf("the runtime reports: %s", bytes.TrimSpace(text))
		default:
			return fmt.Errorf("not a multiplexed stream: frame type %d", head[0])
		}
		for left > 0 {
			b, err := buffered(br)
			if errors.Is(err, io.EOF) {
				return io.ErrUnexpectedEOF
			} else if err != nil {
				return err
			}
			b = b[:min(int64(len(b)), left)]
			left -= int64(len(b))
			if err := m.write(b); err != nil {
				return err
			}
			_, _ = br.Discard(len(b))
		}
		if err := m.end(); err != nil {
			return err
		}
	}
}

// readRaw reads a TTY container's stream: messages end with a newline and all are stdout. The pieces of a line over
// runtimePiece have no newline between them, Docker only repeats the timestamp in the middle of the text (recorded,
// testdata/tty.bin): after exactly one piece the same timestamp again starts the next message.
func readRaw(br *bufio.Reader, m *message) error {
	open := false
	for {
		b, err := buffered(br)
		if errors.Is(err, io.EOF) {
			if open {
				return m.end() // a last line without newline
			}
			return nil
		} else if err != nil {
			return err
		}
		if !open {
			m.begin(agentwire.StreamStdout)
			open = true
		}
		newline := false
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b, newline = b[:i+1], true
		}
		// Stop where the timestamp ends and where a piece may end.
		if !m.stamped {
			if i := bytes.IndexByte(b, ' '); i >= 0 && i+1 < len(b) {
				b, newline = b[:i+1], false
			}
		} else if left := runtimePiece - m.size; left > 0 && left < len(b) {
			b, newline = b[:left], false
		}
		if err := m.write(b); err != nil {
			return err
		}
		_, _ = br.Discard(len(b))
		if newline || m.size == runtimePiece && len(m.stamp) > 0 && startsWith(br, m.stamp) {
			if err := m.end(); err != nil {
				return err
			}
			open = false
		}
	}
}

// buffered returns at least one byte without consuming it, and whatever else is there already.
func buffered(br *bufio.Reader) ([]byte, error) {
	if _, err := br.Peek(1); err != nil {
		return nil, err
	}
	return br.Peek(br.Buffered())
}

// startsWith reports whether p comes next, waiting for no byte more than it takes to tell.
func startsWith(br *bufio.Reader, p []byte) bool {
	for i := range p {
		if b, err := br.Peek(i + 1); err != nil || b[i] != p[i] {
			return false
		}
	}
	return true
}

// message turns the bytes of one runtime message after the other into lines. It holds at most one line's text.
type message struct {
	after agentwire.Cursor
	emit  func(agentwire.Line) error

	numbers numbers
	ts      time.Time // the last readable timestamp; kept across messages

	stream  string
	stamped bool   // the timestamp is dealt with, what comes is text
	stamp   []byte // the timestamp and its space as received; empty when unreadable
	size    int    // text bytes received
	raw     []byte // received, not yet in text
	text    []byte // valid UTF-8, at most agentwire.MaxLineBytes
}

// begin starts a message.
func (m *message) begin(stream string) {
	m.stream, m.stamped, m.size = stream, false, 0
	m.stamp, m.raw, m.text = m.stamp[:0], m.raw[:0], m.text[:0]
}

// write takes the message's next bytes.
func (m *message) write(p []byte) error {
	m.raw = append(m.raw, p...)
	if m.stamped {
		m.size += len(p)
	} else if bytes.IndexByte(m.raw, ' ') >= 0 || len(m.raw) >= maxStamp {
		if err := m.readStamp(); err != nil {
			return err
		}
	}
	if !m.stamped {
		return nil
	}
	// Held back: a rune that may be incomplete, and the line end that end() strips.
	return m.convert(utf8.UTFMax + len("\r\n"))
}

// readStamp splits the timestamp off raw. Without a readable one the whole message is text.
func (m *message) readStamp() error {
	m.stamped = true
	if i := bytes.IndexByte(m.raw, ' '); i >= 0 {
		if ts, err := time.Parse(time.RFC3339Nano, string(m.raw[:i])); err == nil {
			m.ts = ts.UTC()
			m.stamp = append(m.stamp, m.raw[:i+1]...)
			m.raw = append(m.raw[:0], m.raw[i+1:]...)
		}
	}
	m.size = len(m.raw)
	if m.ts.IsZero() {
		return fmt.Errorf("first message without a timestamp: %.64q", m.raw)
	}
	return nil
}

// end finishes the message: its last line goes out, an empty one too.
func (m *message) end() error {
	if !m.stamped {
		if err := m.readStamp(); err != nil {
			return err
		}
	}
	if b, ok := bytes.CutSuffix(m.raw, []byte("\n")); ok {
		m.raw = bytes.TrimSuffix(b, []byte("\r"))
	}
	if err := m.convert(0); err != nil {
		return err
	}
	return m.line()
}

// convert moves raw to text except its last hold bytes, a U+FFFD for each invalid byte, and emits a line whenever the
// next rune does not fit any more.
func (m *message) convert(hold int) error {
	i := 0
	for i < len(m.raw)-hold {
		c, n := utf8.DecodeRune(m.raw[i:])
		if len(m.text)+utf8.RuneLen(c) > agentwire.MaxLineBytes {
			if err := m.line(); err != nil {
				return err
			}
		}
		m.text = utf8.AppendRune(m.text, c)
		i += n
	}
	m.raw = append(m.raw[:0], m.raw[i:]...)
	return nil
}

// line numbers text and emits it when it is above the cursor.
func (m *message) line() error {
	l := agentwire.Line{TS: m.ts, N: m.numbers.next(m.stream, m.ts), Stream: m.stream, Text: string(m.text)}
	m.text = m.text[:0]
	if !m.after.TS.IsZero() && !m.after.Less(l.Pos()) {
		return nil
	}
	return m.emit(l)
}

// numbers hands out the running number per timestamp. It remembers more than the last timestamp: stdout and stderr
// interleave, so the pieces of one long line, all with its timestamp, can have other lines between them (measured: well
// over maxStamps). Bounded: the timestamp unused for longest is forgotten, but never the one a stream is at.
type numbers struct {
	seen           []numbered // least recently used first
	stdout, stderr time.Time  // the last timestamp of each stream
}

type numbered struct {
	ts   time.Time
	next int
}

func (s *numbers) next(stream string, ts time.Time) int {
	if stream == agentwire.StreamStderr {
		s.stderr = ts
	} else {
		s.stdout = ts
	}
	e := numbered{ts: ts}
	for i := len(s.seen) - 1; i >= 0; i-- {
		if s.seen[i].ts.Equal(ts) {
			e = s.seen[i]
			s.seen = append(s.seen[:i], s.seen[i+1:]...)
			break
		}
	}
	if len(s.seen) == maxStamps {
		i := 0
		for s.seen[i].ts.Equal(s.stdout) || s.seen[i].ts.Equal(s.stderr) { // at most two of maxStamps
			i++
		}
		s.seen = append(s.seen[:i], s.seen[i+1:]...)
	}
	n := e.next
	e.next++
	s.seen = append(s.seen, e)
	return n
}
