package agentwire

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	MaxLineBytes = 16 << 10    // Line.Text, bytes; the agent cuts longer lines into several
	BatchBytes   = 1 << 20     // agent: sum of Text bytes that sends a batch
	BatchLines   = 5000        // agent: lines that send a batch
	BatchAge     = time.Second // agent: oldest line's age that sends a batch

	MaxLogsBody        = 4 << 20  // hub: compressed request body
	MaxLogsRaw         = 32 << 20 // hub: decompressed body
	MaxBatchLines      = 20000    // hub: lines per batch
	MaxBatchContainers = 500      // hub: containers per batch
)

// The values of Line.Stream.
const (
	StreamStdout = "stdout"
	StreamStderr = "stderr"
)

// ErrTooLarge is DecodeBatch's answer to a document over MaxLogsRaw.
var ErrTooLarge = errors.New("batch too large")

// Batch is a set of log lines, grouped by container.
type Batch struct {
	Schema     int              `json:"schema"`
	Containers []ContainerLines `json:"containers"`
}

// ContainerLines is one container's lines, ascending by position.
type ContainerLines struct {
	ID      string `json:"id"` // the runtime's container id
	Name    string `json:"name"`
	Image   string `json:"image"`
	Runtime string `json:"runtime"` // docker | podman
	Lines   []Line `json:"lines"`
}

// Line is one log line. (TS, N) is its position in the container's log, see Cursor.
type Line struct {
	TS     time.Time `json:"ts"`
	N      int       `json:"n"`
	Stream string    `json:"stream"` // stdout | stderr
	Text   string    `json:"text"`
}

// Cursor is a position in one container's log: the runtime's timestamp (nanoseconds) and the running number among that
// container's lines with exactly this timestamp, starting at 0. The hub keeps the highest stored position per container
// and drops what is not above it, so an agent may send lines again.
type Cursor struct {
	TS time.Time `json:"ts"`
	N  int       `json:"n"`
}

// Cursors is how far the hub has stored each container, by container id.
type Cursors struct {
	Containers map[string]Cursor `json:"containers"`
}

// BatchResult says what became of a batch's lines.
type BatchResult struct {
	Stored    int `json:"stored"`
	Duplicate int `json:"duplicate"` // dropped: not above the container's cursor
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

// EncodeBatch returns b as gzip-compressed JSON.
func EncodeBatch(b Batch) ([]byte, error) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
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

// DecodeBatch reads what EncodeBatch wrote. The caller limits r (MaxLogsBody); DecodeBatch stops decompressing past
// MaxLogsRaw and returns ErrTooLarge. It checks neither the schema nor the entry limits.
func DecodeBatch(r io.Reader) (Batch, error) {
	zr, err := gzip.NewReader(r)
	if err != nil {
		return Batch{}, fmt.Errorf("decompress batch: %w", err)
	}
	// One byte over the limit tells "too large" from "exactly full".
	raw, err := io.ReadAll(io.LimitReader(zr, MaxLogsRaw+1))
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
