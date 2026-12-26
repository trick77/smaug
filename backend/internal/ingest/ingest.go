// Package ingest turns an agent's batch into log store records: it drops repeated lines and gives ECS lines their
// fields. It is pure, the caller loads the cursors and writes the result.
package ingest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/trick77/smaug/internal/agentwire"
	"github.com/trick77/smaug/internal/logdb"
	"github.com/trick77/smaug/internal/pattern"
)

// StreamFields identify a log stream in the store. Not container_id: it changes with every re-create.
var StreamFields = []string{"host", "container"}

// The values of the field "format".
const (
	formatECS = "ecs"
	formatRaw = "raw"
)

const (
	// maxSkew is how far an app's @timestamp may be from the runtime's before it is taken for wrong.
	maxSkew = 24 * time.Hour
	// hubFields is how many fields the hub sets itself: six in Convert, logdb.PatternField by the caller.
	hubFields = 7
	// maxECSBytes limits an ECS line's message, names and values together. Flattening repeats the parents' names, so
	// a small line can grow a lot; escaped (6 bytes for 1 at worst) it must stay under logdb.MaxRecordBytes, with room
	// for the hub's fields and the punctuation.
	maxECSBytes = 32 << 10
)

// The range of a line's time: what has a unix-nanosecond value.
var (
	minTime = time.Date(1678, 1, 1, 0, 0, 0, 0, time.UTC)
	maxTime = time.Unix(0, math.MaxInt64) // in 2262
)

// Result is what became of a batch.
type Result struct {
	Records   []logdb.Record
	Patterns  []pattern.Candidate                // Patterns[i] is Records[i]'s; its id is the caller's to get and set
	Cursors   map[string]agentwire.StreamCursors // by container id: only where a cursor moved, both streams' values
	Stored    int                                // == len(Records)
	Duplicate int                                // lines not above their stream's cursor
}

// Check says what is wrong with a batch as a whole, nil when nothing is. It knows only faults a correct agent never
// produces; an odd line is no fault, Convert stores it raw.
func Check(b agentwire.Batch) error {
	if b.Schema != agentwire.LogsSchema {
		return fmt.Errorf("schema %d, want %d", b.Schema, agentwire.LogsSchema)
	}
	if n := len(b.Containers); n > agentwire.MaxBatchContainers {
		return fmt.Errorf("%d containers, at most %d", n, agentwire.MaxBatchContainers)
	}
	if n := b.Lines(); n > agentwire.MaxBatchLines {
		return fmt.Errorf("%d lines, at most %d", n, agentwire.MaxBatchLines)
	}
	for i, c := range b.Containers {
		if err := checkContainer(c); err != nil {
			return fmt.Errorf("container %d: %w", i, err)
		}
	}
	return nil
}

func checkContainer(c agentwire.ContainerLines) error {
	if c.ID == "" {
		return errors.New("no id")
	}
	if c.Name == "" {
		return errors.New("no name")
	}
	for _, f := range []struct{ name, value string }{
		{"id", c.ID}, {"name", c.Name}, {"image", c.Image}, {"runtime", c.Runtime},
	} {
		if len(f.value) > agentwire.MaxField {
			return fmt.Errorf("%s longer than %d bytes", f.name, agentwire.MaxField)
		}
	}
	for i, l := range c.Lines {
		if l.TS.Before(minTime) || l.TS.After(maxTime) { // the zero time is before minTime
			return fmt.Errorf("line %d: time out of range", i)
		}
		if l.N < 0 {
			return fmt.Errorf("line %d: negative n", i)
		}
	}
	return nil
}

// Convert turns a checked batch of host's agent into records. cursors is how far each container (by id) is stored.
func Convert(host string, b agentwire.Batch, cursors map[string]agentwire.StreamCursors) Result {
	res := Result{Cursors: map[string]agentwire.StreamCursors{}}
	for _, c := range b.Containers {
		cur, moved := res.Cursors[c.ID] // the same container earlier in this batch
		if !moved {
			cur = cursors[c.ID] // none = zero Cursors, below every checked line
		}
		for _, l := range c.Lines {
			if !cur.Of(l.Stream).Less(l.Pos()) {
				res.Duplicate++
				continue
			}
			cur.Set(l.Stream, l.Pos())
			moved = true
			if l.Text == "" {
				continue
			}
			rec := parse(l)
			rec.Fields["host"] = host
			rec.Fields["container"] = c.Name
			rec.Fields["container_id"] = c.ID
			rec.Fields["image"] = c.Image
			rec.Fields["stream"] = agentwire.StreamStdout
			if l.Stream == agentwire.StreamStderr {
				rec.Fields["stream"] = agentwire.StreamStderr
			}
			res.Records = append(res.Records, rec)
			res.Patterns = append(res.Patterns, candidate(rec))
		}
		if moved {
			res.Cursors[c.ID] = cur
		}
	}
	res.Stored = len(res.Records)
	return res
}

// candidate is what a finished record's pattern is made of. A line that names no app has its container's name.
func candidate(rec logdb.Record) pattern.Candidate {
	app := rec.Fields[logdb.AppField]
	if app == "" {
		app = serviceOf(rec.Fields["container"])
	}
	return pattern.Candidate{App: app, Level: logdb.LevelOf(rec.Fields["log.level"]).String(),
		Template: pattern.Mask(rec.Msg), Raw: rec.Fields["format"] == formatRaw}
}

// oneOffRE is what `docker compose run` ends a container's name in, with underscores before Compose v2.
var oneOffRE = regexp.MustCompile(`(?:-run-|_run_)[0-9a-f]{12}$`)

// serviceOf cuts a one-off run's suffix off a container's name. It is random: with it every run of `docker compose run
// --rm` would make new patterns, and no mute would last.
func serviceOf(container string) string { return oneOffRE.ReplaceAllString(container, "") }

// parse returns the line's record without the fields that name its origin.
func parse(l agentwire.Line) logdb.Record {
	if rec, ok := parseECS(l); ok {
		rec.Fields["format"] = formatECS
		return rec
	}
	return logdb.Record{
		Time: l.TS, Msg: cut(l.Text, agentwire.MaxLineBytes), Fields: map[string]string{"format": formatRaw},
	}
}

// parseECS reads an ECS Logging line: a JSON object with a message and an RFC 3339 @timestamp. Not ok also when the
// store would not keep the record as it is (see logdb's limits): raw, the line is at least there.
func parseECS(l agentwire.Line) (logdb.Record, bool) {
	text := []byte(l.Text)
	if len(text) > agentwire.MaxLineBytes || !isObject(text) || !json.Valid(text) {
		return logdb.Record{}, false
	}
	f := flattener{fields: map[string]string{}}
	if !f.object("", text) || f.message == "" {
		return logdb.Record{}, false
	}
	ts, err := time.Parse(time.RFC3339, f.timestamp) // accepts a fraction too
	if err != nil {
		return logdb.Record{}, false
	}
	if ts.Sub(l.TS).Abs() > maxSkew {
		ts = l.TS
	}
	return logdb.Record{Time: ts, Msg: f.message, Fields: f.fields}, true
}

// flattener collects an ECS line's fields. It walks the keys in the line's order, so of two values for one name
// ("a.b" next to {"a":{"b":…}} too) the last one wins, always the same.
type flattener struct {
	message   string
	timestamp string
	fields    map[string]string
	size      int // bytes taken so far, overwritten values included
}

// object adds the members of raw, a valid JSON object. It reports false when the line is not ECS or exceeds a limit.
func (f *flattener) object(prefix string, raw []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if _, err := dec.Token(); err != nil { // the opening brace
		return false
	}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return false
		}
		key, _ := tok.(string)
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return false
		}
		if !f.member(prefix, key, val) {
			return false
		}
	}
	return true
}

func (f *flattener) member(prefix, key string, val json.RawMessage) bool {
	if key == "" {
		return true
	}
	if prefix == "" {
		switch key {
		case "_time", "_msg", "_stream", "_stream_id":
			return true
		case "message":
			return f.text(&f.message, val)
		case "@timestamp":
			return f.text(&f.timestamp, val)
		}
	}
	name := prefix + key
	// Checked before descending: it also bounds the depth, and with it the rescanning of nested objects.
	if len(name) > logdb.MaxFieldName {
		return false
	}
	value := string(val)
	switch val[0] {
	case 'n': // null
		return true
	case '{':
		return f.object(name+".", val)
	case '"':
		if json.Unmarshal(val, &value) != nil {
			return false
		}
	}
	f.fields[name] = value
	f.size += len(name) + len(value)
	return f.size <= maxECSBytes && len(f.fields)+hubFields <= logdb.MaxFields
}

// text reads val into dst, false when it is not a string.
func (f *flattener) text(dst *string, val json.RawMessage) bool {
	if val[0] != '"' || json.Unmarshal(val, dst) != nil {
		return false
	}
	f.size += len(*dst)
	return f.size <= maxECSBytes
}

// isObject spares the plain text lines, most of a foreign container's, the JSON scanner.
func isObject(text []byte) bool {
	text = bytes.TrimLeft(text, " \t\r\n")
	return len(text) > 0 && text[0] == '{'
}

// cut returns at most limit bytes of s and does not split a rune.
func cut(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	end := limit
	for end > limit-utf8.UTFMax && !utf8.RuneStart(s[end]) {
		end--
	}
	if !utf8.RuneStart(s[end]) { // no UTF-8 anyway
		end = limit
	}
	return strings.Clone(s[:end]) // do not keep the whole line alive
}
