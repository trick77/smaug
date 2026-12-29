package agentwire

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

const (
	// LogsPath takes a POST with a gzip-compressed JSON Batch and answers a BatchResult.
	LogsPath = "/api/agent/v1/logs"
	// CursorsPath answers a GET with the Cursors of the agent's host.
	CursorsPath = "/api/agent/v1/cursors"
)

// LogsSchema is the Batch version this package describes.
const LogsSchema = 1

// ExcludeLabel is the container label whose value "true" takes a container out of the collection.
const ExcludeLabel = "smaug.exclude"

// Limits. What the agent keeps stays well under what the hub enforces, so a correct agent is never refused.
const (
	MaxLineBytes = 16 << 10        // Line.Text, bytes; the agent cuts longer lines into several
	BatchBytes   = 1 << 20         // agent: sum of Text bytes that sends a batch
	BatchLines   = 5000            // agent: lines that send a batch
	BatchAge     = 5 * time.Second // agent: oldest line's age that sends a batch, unless AGENT_BATCH_AGE is set

	MaxLogsBody        = 4 << 20  // hub: compressed request body
	MaxLogsRaw         = 32 << 20 // hub: decompressed body
	MaxBatchLines      = 20000    // hub: lines per batch
	MaxBatchContainers = 500      // hub: containers per batch
)

// The values of Line.Stream. StreamJournal is every line's of a journal source; its cursor lies in the Stdout slot of
// StreamCursors.
const (
	StreamStdout  = "stdout"
	StreamStderr  = "stderr"
	StreamJournal = "journal"
)

// A source of the host's systemd journal (a unit, the kernel, …) travels as a ContainerLines with the Runtime
// RuntimeJournal, its name behind JournalIDPrefix as ID, and no Image.
const (
	RuntimeJournal  = "journal"
	JournalIDPrefix = "journal:"
)

// ErrTooLarge is DecodeBatch's answer to a document over MaxLogsRaw.
var ErrTooLarge = errors.New("batch too large")

// Batch is a set of log lines, grouped by container.
type Batch struct {
	Schema     int              `json:"schema"`
	Containers []ContainerLines `json:"containers"`
	// Masked is how many of the lines the agent's secret masking changed. An agent older than this field sends none.
	Masked int `json:"masked,omitempty"`
}

// ContainerLines is one container's lines in the order the runtime delivered them: ascending by position only within
// one stream, the other one may be ahead.
type ContainerLines struct {
	ID      string `json:"id"` // the runtime's container id
	Name    string `json:"name"`
	Image   string `json:"image"`
	Runtime string `json:"runtime"` // docker | podman | journal
	Lines   []Line `json:"lines"`
}

// Line is one log line. (TS, N) is its position in its stream of the container's log, see Cursor.
type Line struct {
	TS     time.Time `json:"ts"`
	N      int       `json:"n"`
	Stream string    `json:"stream"` // stdout | stderr | journal
	Text   string    `json:"text"`
	// Level is set only for journal lines: the level the agent determined, one of linelevel's names.
	Level  string `json:"level,omitempty"`
	Masked bool   `json:"-"` // the agent's own mark for Batch.Masked, never on the wire
}

// Cursor is a position in one stream of one container's log: the runtime's timestamp (nanoseconds) and the running
// number among that stream's lines with exactly this timestamp, starting at 0. The hub keeps the highest stored
// position per container and stream and drops what is not above it, so an agent may send lines again.
//
// Per stream, because only there the runtime's order is the timestamps' order: with both streams busy Docker delivers
// lines after some of the other stream with a higher timestamp, one cursor for both would drop them.
//
// A journal line's N comes from journald's own sequence number instead: it only ascends, neither from 0 nor without gaps.
type Cursor struct {
	TS time.Time `json:"ts"`
	N  int       `json:"n"`
}

// StreamCursors is one container's cursors. A stream's zero Cursor: nothing stored of it.
type StreamCursors struct {
	Stdout Cursor `json:"stdout,omitzero"`
	Stderr Cursor `json:"stderr,omitzero"`
}

// Cursors is how far the hub has stored each container, by container id.
type Cursors struct {
	Containers map[string]StreamCursors `json:"containers"`
}

// BatchResult says what became of a batch's lines.
type BatchResult struct {
	Stored    int `json:"stored"`
	Duplicate int `json:"duplicate"` // dropped: not above the cursor of its container and stream
}

// IsZero reports whether c is no position: every line has a timestamp.
func (c Cursor) IsZero() bool { return c.TS.IsZero() }

// Of is the cursor of a Line.Stream; what is not stderr counts as stdout, the journal too.
func (s StreamCursors) Of(stream string) Cursor {
	if stream == StreamStderr {
		return s.Stderr
	}
	return s.Stdout
}

// Set replaces the cursor Of returns.
func (s *StreamCursors) Set(stream string, c Cursor) {
	if stream == StreamStderr {
		s.Stderr = c
	} else {
		s.Stdout = c
	}
}

// Latest is the higher of the two cursors, zero when neither is set.
func (s StreamCursors) Latest() Cursor {
	if s.Stdout.Less(s.Stderr) {
		return s.Stderr
	}
	return s.Stdout
}

// Pos is the line's position.
func (l Line) Pos() Cursor { return Cursor{TS: l.TS, N: l.N} }

// Less reports whether c comes strictly before o. It compares instants, the time zone does not matter.
func (c Cursor) Less(o Cursor) bool {
	if !c.TS.Equal(o.TS) {
		return c.TS.Before(o.TS)
	}
	return c.N < o.N
}

// Lines counts the lines of all containers.
func (b Batch) Lines() int {
	n := 0
	for _, c := range b.Containers {
		n += len(c.Lines)
	}
	return n
}

// gzipWriters keeps the compressors, most of a megabyte each.
var gzipWriters = sync.Pool{New: func() any { return gzip.NewWriter(io.Discard) }}

// EncodeBatch returns b as gzip-compressed JSON. The slice is the caller's.
func EncodeBatch(b Batch) ([]byte, error) {
	var buf bytes.Buffer
	zw := gzipWriters.Get().(*gzip.Writer)
	defer func() {
		zw.Reset(io.Discard) // lets go of buf
		gzipWriters.Put(zw)
	}()
	zw.Reset(&buf)
	enc := json.NewEncoder(zw)
	enc.SetEscapeHTML(false) // log lines are full of <, > and &
	if err := enc.Encode(b); err != nil {
		return nil, fmt.Errorf("encode batch: %w", err)
	}
	if err := zw.Close(); err != nil {
		return nil, fmt.Errorf("compress batch: %w", err)
	}
	return buf.Bytes(), nil
}

// unzipper is a decompressor with its input buffer. Both start over with a Reset, whatever the last input did to them.
type unzipper struct {
	in  bufio.Reader
	zip gzip.Reader
}

var unzippers = sync.Pool{New: func() any { return new(unzipper) }}

// DecodeBatch reads what EncodeBatch wrote. The caller limits r (MaxLogsBody); DecodeBatch stops decompressing past
// MaxLogsRaw and returns ErrTooLarge. It checks neither the schema nor the entry limits.
func DecodeBatch(r io.Reader) (Batch, error) {
	u := unzippers.Get().(*unzipper)
	defer func() {
		u.in.Reset(nil) // lets go of r
		unzippers.Put(u)
	}()
	u.in.Reset(r)
	if err := u.zip.Reset(&u.in); err != nil {
		return Batch{}, fmt.Errorf("decompress batch: %w", err)
	}
	// One byte over the limit tells "too large" from "exactly full".
	raw, err := io.ReadAll(io.LimitReader(&u.zip, MaxLogsRaw+1))
	if err != nil {
		return Batch{}, fmt.Errorf("decompress batch: %w", err)
	}
	if len(raw) > MaxLogsRaw {
		return Batch{}, ErrTooLarge
	}
	var b Batch
	if err := json.Unmarshal(raw, &b); err != nil { // refuses trailing data, unlike a Decoder
		return Batch{}, fmt.Errorf("decode batch: %w", err)
	}
	return b, nil
}
