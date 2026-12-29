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
	// maxFault caps the text quoted from a runtime's fault.
	maxFault = 512
)

// reorderWindow is how far before the higher cursor a resume starts reading, to find the lines of the lagging stream
// that the leading one overtook.
//
// Measured on Docker 29.10.2 (json-file and local, both streams busy, 10,000 and 200,000 lines each): within a stream
// the timestamps never go back; a line arrived at most 11.5 ms after one of the other stream with a higher timestamp,
// 28.5 ms with twice as many spinning processes as CPUs. A line of the lagging stream older than the window was thus
// delivered, and stored, before the leading stream's cursor line. Reading from the lagging cursor instead could re-read
// days of the busy stream on every restart.
//
// A minute, not a few seconds, for the one case the writer decides: every piece of a line over runtimePiece carries the
// first piece's timestamp, however long the program takes to finish the line. A piece later than the window is lost if
// a resume falls into its line: the pieces before it are not read again, its number starts over.
const reorderWindow = time.Minute

// The stream types of a multiplexed frame.
const (
	frameStdout = 1
	frameStderr = 2
	frameSystem = 3 // the daemon's own fault while it reads the log, not a line of the container
)

// LogOptions says where to start and whether to stay.
type LogOptions struct {
	After  agentwire.StreamCursors // neither set: read from Since
	Since  time.Time               // used only without After; zero = everything the runtime has
	Follow bool                    // keep reading until the container stops or ctx ends
	// ClockBack, if set, is told once when a stream's timestamps go back from mark to ts, before the line at ts: what
	// comes until they pass mark is not above a cursor at mark.
	ClockBack func(stream string, mark, ts time.Time)
}

// ErrGone is Logs' answer for a container that is removed, or being removed: Docker refuses its log with 409 then.
// There is nothing to try again.
var ErrGone = errors.New("the container is gone")

// ErrUnreadable is Logs' answer for a container whose log driver does not support reading: "none", or one Docker
// refuses the log of with 501. The driver is fixed when the container is created, so there is nothing to try again.
var ErrUnreadable = errors.New("the container's log cannot be read")

// noLogDriver is the log driver of a container that keeps no log.
const noLogDriver = "none"

// goneError marks err with ErrGone when it stands for a removed container.
func goneError(err error) error {
	var ae *answerError
	if errors.As(err, &ae) && (ae.code == http.StatusNotFound || ae.code == http.StatusConflict) {
		return fmt.Errorf("%w: %w", ErrGone, err)
	}
	return err
}

// Logs reads container id's log and calls emit for each line, in the runtime's order. It returns nil when the stream
// ended (not following: all read; following: the container stopped), ctx's error when ctx ended, emit's error when emit
// failed, any other error for a runtime fault (the error names socket and container; ErrGone is in it when the container
// is gone, ErrUnreadable when its log driver does not support reading).
//
// A line's position is reproducible: its TS is the runtime's, its N counts its stream's lines with exactly this TS.
// What the runtime delivers as one message is one line, cut only above agentwire.MaxLineBytes; a line the runtime
// itself delivers in pieces stays in pieces. With After only lines above their stream's cursor are emitted, numbered as
// in the first read. A message without a readable timestamp takes the TS of its stream's previous line, else the other
// stream's, text untouched; as the first one it is a fault.
func (r *Runtime) Logs(ctx context.Context, id string, opt LogOptions, emit func(agentwire.Line) error) error {
	path := "/containers/" + url.PathEscape(id)
	var info struct {
		Config struct {
			Tty bool `json:"Tty"`
		} `json:"Config"`
		HostConfig struct {
			LogConfig struct {
				Type string `json:"Type"`
			} `json:"LogConfig"`
		} `json:"HostConfig"`
	}
	if err := r.get(ctx, path+"/json", &info); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return goneError(err) // names the socket, and the container in its path
	}
	// Not asked for: dockerd logs each refused log request as an error, and the agent reads its journal. The other
	// drivers without reading support are told by the 501: Docker keeps a readable copy for most of them.
	if info.HostConfig.LogConfig.Type == noLogDriver {
		return fmt.Errorf("socket %s: container %s: log driver %q: %w", r.socket, id, noLogDriver, ErrUnreadable)
	}
	var emitErr error
	m := &message{after: opt.After, clockBack: opt.ClockBack, emit: func(l agentwire.Line) error {
		emitErr = emit(l)
		return emitErr
	}}
	err := r.readLogs(ctx, path+"/logs?"+logsQuery(opt), info.Config.Tty, m)
	switch {
	case err == nil:
		return nil
	case emitErr != nil:
		return emitErr
	case ctx.Err() != nil:
		return ctx.Err()
	}
	return fmt.Errorf("socket %s: container %s: logs: %w", r.socket, id, goneError(err))
}

// sinceParam is t as the API's since, exact to the nanosecond.
func sinceParam(t time.Time) string { return fmt.Sprintf("%d.%09d", t.Unix(), t.Nanosecond()) }

// logsQuery is the query of a logs request.
//
// Measured on Docker 29.10 (json-file and local, read once and followed): since is exact to the nanosecond and
// inclusive, "<seconds>" means that second's .000000000, and every line from the first match on follows. A resume asks
// from a whole second, reorderWindow before the higher cursor: no group of equal timestamps is entered in the middle,
// so numbering from 0 gives the positions of the first read, and what is not above its cursor is dropped anyway.
func logsQuery(opt LogOptions) string {
	q := url.Values{"stdout": {"1"}, "stderr": {"1"}, "timestamps": {"1"}, "follow": {"0"}}
	if opt.Follow {
		q.Set("follow", "1")
	}
	switch latest := opt.After.Latest(); {
	case !latest.IsZero():
		if s := latest.TS.Add(-reorderWindow).Unix(); s > 0 {
			q.Set("since", strconv.FormatInt(s, 10))
		}
	case opt.Since.Unix() > 0: // a zero time lies far before the epoch
		q.Set("since", sinceParam(opt.Since))
	}
	return q.Encode()
}

// readLogs runs one logs request and feeds its messages to m.
func (r *Runtime) readLogs(ctx context.Context, path string, tty bool, m *message) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiBase+path, nil)
	if err != nil {
		return err
	}
	resp, err := r.logs.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotImplemented:
		return fmt.Errorf("%w: %w", ErrUnreadable, statusError(resp))
	default:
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
	return &answerError{code: resp.StatusCode, msg: msg}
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
	after     agentwire.StreamCursors
	emit      func(agentwire.Line) error
	clockBack func(stream string, mark, ts time.Time) // may be nil

	// Kept across messages, per stream:
	next agentwire.StreamCursors // the last timestamp and the next number in it
	high agentwire.StreamCursors // the highest timestamp; N = 1 once clockBack was told that it is behind that

	stream  string
	ts      time.Time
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
	if m.ts = m.next.Of(m.stream).TS; m.ts.IsZero() {
		m.ts = m.next.Latest().TS
	}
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
	i, end := 0, len(m.raw)-hold
	for i < end {
		run := validPrefix(m.raw[i : i+min(end-i, agentwire.MaxLineBytes-len(m.text))])
		m.text = append(m.text, m.raw[i:i+run]...)
		if i += run; i >= end {
			break
		}
		// An invalid byte, or a rune across the end of the line or of what is not held back.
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

// validPrefix is the length of p's longest prefix of whole, valid runes. It looks at no byte behind the first rune that
// is not: a text full of invalid bytes would cost quadratic time otherwise.
func validPrefix(p []byte) int {
	const nonASCII = 0x8080808080808080 // the high bits of eight bytes
	i := 0
	for {
		for len(p)-i >= 8 && binary.NativeEndian.Uint64(p[i:])&nonASCII == 0 {
			i += 8
		}
		for i < len(p) && p[i] < utf8.RuneSelf {
			i++
		}
		if i == len(p) {
			return i
		}
		c, n := utf8.DecodeRune(p[i:])
		if c == utf8.RuneError && n == 1 {
			return i
		}
		i += n
	}
}

// line numbers text and emits it when it is above its stream's cursor. A stream's equal timestamps come in a row,
// whatever the other stream has in between, so the last one is all there is to remember.
func (m *message) line() error {
	m.watchClock()
	pos := m.next.Of(m.stream)
	if !pos.TS.Equal(m.ts) {
		pos = agentwire.Cursor{TS: m.ts}
	}
	m.next.Set(m.stream, agentwire.Cursor{TS: pos.TS, N: pos.N + 1})
	l := agentwire.Line{TS: pos.TS, N: pos.N, Stream: m.stream, Text: string(m.text)}
	m.text = m.text[:0]
	if !m.after.Of(m.stream).Less(pos) {
		return nil
	}
	l.Text, l.Masked = Redact(l.Text)
	return m.emit(l)
}

// watchClock tells clockBack when the message's timestamp is the first behind its stream's highest one. Not when the
// cursor is past that mark already: a resume reads the lines around an old step once more.
func (m *message) watchClock() {
	high := m.high.Of(m.stream)
	if !m.ts.Before(high.TS) {
		if m.ts.After(high.TS) {
			m.high.Set(m.stream, agentwire.Cursor{TS: m.ts})
		}
		return
	}
	if high.N > 0 || m.clockBack == nil || high.TS.Before(m.after.Of(m.stream).TS) {
		return
	}
	m.high.Set(m.stream, agentwire.Cursor{TS: high.TS, N: 1})
	m.clockBack(m.stream, high.TS, m.ts)
}
