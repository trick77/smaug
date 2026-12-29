// Package ingest turns an agent's batch into log store records: it drops repeated lines and gives ECS lines their
// fields. It is pure, the caller loads the cursors and writes the result.
package ingest

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/trick77/smaug/internal/agentwire"
	"github.com/trick77/smaug/internal/linelevel"
	"github.com/trick77/smaug/internal/logdb"
	"github.com/trick77/smaug/internal/pattern"
)

// StreamFields identify a log stream in the store. Not container_id: it changes with every re-create. The container's
// name is without a one-off run's suffix: with it each run would be a new stream.
var StreamFields = []string{"host", "container"}

// The values of the field "format".
const (
	formatECS = "ecs"
	formatRaw = "raw"
)

const (
	// maxSkew is how far an app's @timestamp may be from the runtime's before it is taken for wrong.
	maxSkew = 24 * time.Hour
	// hubFields is how many fields the hub sets itself: seven in Convert, logdb.PatternField by the caller.
	hubFields = 8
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
	Patterns  []pattern.Candidate                // Patterns[i] is Records[i]'s; its Arrival and id are the caller's to set
	Journal   []bool                             // Journal[i] is Records[i]'s: the line came from a journal source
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
	if n := b.Lines(); n > 0 {
		res.Records = make([]logdb.Record, 0, n)
	}
	p := newParser()
	for _, c := range b.Containers {
		journal := c.Runtime == agentwire.RuntimeJournal
		service := logdb.ServiceOf(c.Name)
		name := c.Name
		if !journal {
			name = service
		}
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
			rec := p.parse(l, journal)
			rec.Fields["host"] = host
			rec.Fields["container"] = name
			if name != c.Name {
				rec.Fields["container_run"] = c.Name
			} else {
				delete(rec.Fields, "container_run") // the hub's name, a line must not pass for a one-off run's
			}
			rec.Fields["container_id"] = c.ID
			rec.Fields["image"] = c.Image
			switch {
			case journal:
				rec.Fields["stream"] = agentwire.StreamJournal
			case l.Stream == agentwire.StreamStderr:
				rec.Fields["stream"] = agentwire.StreamStderr
			default:
				rec.Fields["stream"] = agentwire.StreamStdout
			}
			res.Records = append(res.Records, rec)
			res.Patterns = append(res.Patterns, candidate(rec, service))
			res.Journal = append(res.Journal, journal)
		}
		if moved {
			res.Cursors[c.ID] = cur
		}
	}
	res.Stored = len(res.Records)
	return res
}

// candidate is what a finished record's pattern is made of. A line that names no app has service, its container's.
func candidate(rec logdb.Record, service string) pattern.Candidate {
	app := strings.Clone(rec.Fields[logdb.AppField]) // the registry keeps it for good, not the line it is a part of
	if app == "" {
		app = service
	}
	return pattern.Candidate{App: app, Level: logdb.LevelOf(rec.Fields["log.level"]).String(),
		Template: pattern.Mask(rec.Msg), Raw: rec.Fields["format"] == formatRaw, Time: rec.Time}
}

// parser reads the lines of one Convert call: what it allocates serves all of them. The strings it hands out are parts
// of the line's text where the text holds them as they are, so a record keeps its line alive.
type parser struct {
	in     strings.Reader
	dec    *jsontext.Decoder
	names  map[string]string // each field name once: the lines of an app repeat them
	buf    []byte            // for unescaping
	fields int               // the last ECS line's number of fields, the next one's is likely the same

	line flattener
}

// Options of the decoder: what encoding/json accepts, log lines are not all clean.
var decoderOptions = []jsontext.Options{jsontext.AllowDuplicateNames(true), jsontext.AllowInvalidUTF8(true)}

func newParser() *parser {
	return &parser{dec: jsontext.NewDecoder(strings.NewReader(""), decoderOptions...), names: map[string]string{}}
}

// parse returns the line's record without the fields that name its origin. journal says that it is a journal source's.
func (p *parser) parse(l agentwire.Line, journal bool) logdb.Record {
	if rec, ok := p.parseECS(l); ok {
		rec.Fields["format"] = formatECS
		// The agent shipped the entry for its priority, a level outside ECS or one only it knows (syslog's "alert").
		own, has := rec.Fields["log.level"]
		if level := linelevel.Named(l.Level); journal && level != "" && linelevel.Named(own) == "" &&
			(has || len(rec.Fields) <= logdb.MaxFields-hubFields) { // one field more than hubFields counts
			rec.Fields["log.level"] = level
		}
		return rec
	}
	rec := logdb.Record{
		Time: l.TS, Msg: cut(l.Text, agentwire.MaxLineBytes), Fields: map[string]string{"format": formatRaw},
	}
	var level string
	if journal {
		level = linelevel.Named(l.Level) // the agent knows the entry's priority and which piece is its first
	} else if l.N == 0 {
		// Behind another line of the same time it is most likely the rest of one the runtime cut: it begins anywhere, in
		// a URL too. Whether the line before was a full piece cannot be seen here, the agent's masking changes its length.
		level = linelevel.Raw(l.Text)
	}
	if level != "" {
		rec.Fields["log.level"] = level
	}
	return rec
}

// parseECS reads an ECS Logging line: a JSON object with a message and an RFC 3339 @timestamp. Not ok also when the
// store would not keep the record as it is (see logdb's limits): raw, the line is at least there.
func (p *parser) parseECS(l agentwire.Line) (logdb.Record, bool) {
	if len(l.Text) > agentwire.MaxLineBytes || !isObject(l.Text) {
		return logdb.Record{}, false
	}
	p.in.Reset(l.Text)
	p.dec.Reset(&p.in, decoderOptions...)
	p.line = flattener{text: l.Text, name: p.line.name[:0], fields: make(map[string]string, p.fields+hubFields)}
	f := &p.line
	if !p.object() || f.message == "" {
		return logdb.Record{}, false
	}
	// Read to the end: one object and nothing behind it, else the line is no JSON as a whole.
	if _, err := p.dec.ReadToken(); !errors.Is(err, io.EOF) {
		return logdb.Record{}, false
	}
	p.fields = len(f.fields)
	ts, err := time.Parse(time.RFC3339, f.timestamp) // accepts a fraction too
	if err != nil {
		return logdb.Record{}, false
	}
	if ts.Sub(l.TS).Abs() > maxSkew {
		ts = l.TS
	}
	return logdb.Record{Time: ts, Msg: f.message, Fields: f.fields}, true
}

// flattener holds what one ECS line gave so far.
type flattener struct {
	text      string
	name      []byte // of the member being read, its parents' included
	message   string
	timestamp string
	fields    map[string]string
	size      int // bytes taken so far, overwritten values included
}

// object adds the members of the object that comes next, their names behind what line.name holds. It walks them in the
// line's order, so of two values for one name ("a.b" next to {"a":{"b":…}} too) the last one wins, always the same.
// It reports false when the line is no JSON, not ECS or exceeds a limit.
func (p *parser) object() bool {
	if _, err := p.dec.ReadToken(); err != nil { // the opening brace
		return false
	}
	f := &p.line
	prefix := len(f.name)
	for p.dec.PeekKind() == jsontext.KindString {
		key, err := p.dec.ReadValue()
		if err != nil {
			return false
		}
		if inner := key[1 : len(key)-1]; verbatim(inner) {
			f.name = append(f.name, inner...)
		} else {
			f.name = unquote(f.name, key)
		}
		if !p.member(prefix) {
			return false
		}
		f.name = f.name[:prefix]
	}
	_, err := p.dec.ReadToken() // the closing brace, or what is wrong
	return err == nil
}

// member reads the value of the member line.name, whose own part begins at prefix.
func (p *parser) member(prefix int) bool {
	f := &p.line
	if len(f.name) == prefix {
		return p.dec.SkipValue() == nil
	}
	if prefix == 0 {
		switch string(f.name) {
		case "_time", "_msg", "_stream", "_stream_id":
			return p.dec.SkipValue() == nil
		case "message":
			return p.text(&f.message)
		case "@timestamp":
			return p.text(&f.timestamp)
		}
	}
	// Checked before descending: it also bounds the depth.
	if len(f.name) > logdb.MaxFieldName {
		return false
	}
	if p.dec.PeekKind() == jsontext.KindBeginObject {
		f.name = append(f.name, '.')
		return p.object()
	}
	value, kind, ok := p.value()
	if !ok || kind == jsontext.KindNull {
		return ok
	}
	name, known := p.names[string(f.name)]
	if !known {
		name = string(f.name)
		p.names[name] = name
	}
	f.fields[name] = value
	f.size += len(name) + len(value)
	return f.size <= maxECSBytes && len(f.fields)+hubFields <= logdb.MaxFields
}

// text reads the next value into dst, false when it is not a string.
func (p *parser) text(dst *string) bool {
	value, kind, ok := p.value()
	if !ok || kind != jsontext.KindString {
		return false
	}
	*dst = value
	p.line.size += len(value)
	return p.line.size <= maxECSBytes
}

// value reads the next value: a string's content, anything else as the line writes it.
func (p *parser) value() (string, jsontext.Kind, bool) {
	val, err := p.dec.ReadValue()
	if err != nil {
		return "", jsontext.KindInvalid, false
	}
	end := int(p.dec.InputOffset())
	written := p.line.text[end-len(val) : end]
	kind := val.Kind()
	if kind != jsontext.KindString {
		return written, kind, true
	}
	if verbatim(val[1 : len(val)-1]) {
		return written[1 : len(written)-1], kind, true
	}
	p.buf = unquote(p.buf[:0], val)
	return string(p.buf), kind, true
}

// verbatim reports whether the content of a valid JSON string stands for itself.
func verbatim(s []byte) bool {
	return bytes.IndexByte(s, '\\') < 0 && utf8.Valid(s)
}

// unquote appends the content of val, a string the decoder has accepted.
func unquote(dst []byte, val jsontext.Value) []byte {
	dst, _ = jsontext.AppendUnquote(dst, val) // the error names invalid UTF-8 or a lone surrogate, replaced by U+FFFD
	return dst
}

// isObject spares the plain text lines, most of a foreign container's, the JSON scanner.
func isObject(text string) bool {
	text = strings.TrimLeft(text, " \t\r\n")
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
