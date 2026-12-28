package journal

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/trick77/smaug/internal/agent/collect"
	"github.com/trick77/smaug/internal/agentwire"
	"github.com/trick77/smaug/internal/linelevel"
)

// outputFields is what journalctl is asked for; the timestamp and the sequence number come always.
const outputFields = "MESSAGE,PRIORITY,_SYSTEMD_UNIT,SYSLOG_IDENTIFIER,_COMM,_TRANSPORT,CONTAINER_ID,CONTAINER_ID_FULL"

const (
	// maxPieces is how many lines one entry may become. Also the factor between the N of two entries: a position must
	// come from the entry alone, or a second read would number the lines differently.
	maxPieces = 8
	// maxSeq keeps N an int; maxMicros keeps the time within what the hub takes (nanoseconds in an int64): it refuses the
	// whole batch for one line outside.
	maxSeq    = math.MaxInt/maxPieces - 1
	maxMicros = math.MaxInt64 / 1000
	// maxName leaves room for the prefix: the hub limits the id too.
	maxName = agentwire.MaxField - len(agentwire.JournalIDPrefix)

	masked = "<masked>"
)

var (
	// identRE is a program name fit for a source. Any process picks its own: free text would make a source per line.
	identRE = regexp.MustCompile(`^[A-Za-z0-9_.@-]{1,64}$`)
	// proctitleRE is an audit record's command line, quoted or hex, with the arguments and the secrets in them.
	proctitleRE = regexp.MustCompile(`proctitle=(?:"[^"]*(?:"|$)|[^ "][^ ]*)`)
	// generatedRE is a unit with a new name for every run: systemd-run's, and podman's health checks, named after the
	// container's id.
	generatedRE = regexp.MustCompile(`^(?:` + transientUnit + `\.service$|[0-9a-f]{64})`)
	// describedRE is such a unit, or its timer or scope, in systemd's own messages, and the description behind it:
	// systemd-run's default is the whole command line.
	describedRE = regexp.MustCompile(`(?s)((?:^|\s)` + transientUnit + `\.[a-z]+ - ).+`)
	// commandRE is a command line up to the text's end; not SUBCOMMAND= or DB_COMMAND=.
	commandRE = regexp.MustCompile(`(?s)\bCOMMAND=.*`)
)

// transientUnit is what systemd-run names a unit, without the type.
const transientUnit = `run-(?:u\d+|r[0-9a-f]+|p\d+-i\d+)`

// field is the text of a journal field, its first value when it occurs several times.
type field string

// UnmarshalJSON reads what journalctl writes for a field: a string, an array of numbers for bytes that are no UTF-8 text,
// null, or an array of those when the entry has the field more than once.
func (f *field) UnmarshalJSON(b []byte) error {
	*f = ""
	if b[0] != '[' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*f = field(s)
		return nil
	}
	if first := bytes.TrimLeft(b[1:], " \t\r\n")[0]; first < '0' || first > '9' { // several values, or none
		var values []json.RawMessage
		if err := json.Unmarshal(b, &values); err != nil || len(values) == 0 {
			return err
		}
		return f.UnmarshalJSON(values[0])
	}
	var numbers []uint16 // a []uint8 would be base64
	if err := json.Unmarshal(b, &numbers); err != nil {
		return err
	}
	raw := make([]byte, len(numbers))
	for i, n := range numbers {
		if n > math.MaxUint8 {
			return fmt.Errorf("%d is no byte", n)
		}
		raw[i] = byte(n)
	}
	*f = field(bytes.ToValidUTF8(raw, nil))
	return nil
}

// entry is one journal entry.
type entry struct {
	Message       field `json:"MESSAGE"`
	Priority      field `json:"PRIORITY"`
	Unit          field `json:"_SYSTEMD_UNIT"`
	Identifier    field `json:"SYSLOG_IDENTIFIER"`
	Comm          field `json:"_COMM"`
	Transport     field `json:"_TRANSPORT"`
	Container     field `json:"CONTAINER_ID"`
	ContainerFull field `json:"CONTAINER_ID_FULL"`
	Realtime      field `json:"__REALTIME_TIMESTAMP"`
	Seqnum        field `json:"__SEQNUM"`

	ts  time.Time
	seq int
}

// parse reads one line of journalctl's output; not ok without a message or a position.
func parse(doc []byte) (entry, bool) {
	var e entry
	if len(doc) == 0 || json.Unmarshal(doc, &e) != nil || e.Message == "" {
		return entry{}, false
	}
	micros, err := strconv.ParseInt(string(e.Realtime), 10, 64)
	if err != nil || micros <= 0 || micros > maxMicros {
		return entry{}, false
	}
	seq, err := strconv.ParseInt(string(e.Seqnum), 10, 64)
	if err != nil || seq < 0 || seq > maxSeq {
		return entry{}, false
	}
	e.ts, e.seq = time.UnixMicro(micros).UTC(), int(seq)
	return e, true
}

// lines is what of the entry is shipped: nothing below warn, else its text, in pieces when it is longer than a line.
func (e *entry) lines() (Source, []agentwire.Line) {
	// A container's output, from Docker's journald driver or podman: the runtime's reader has it, and a container taken
	// out of collection must not come in through here.
	if e.Container != "" || e.ContainerFull != "" {
		return Source{}, nil
	}
	level := e.level()
	if level != linelevel.Warn && level != linelevel.Error {
		return Source{}, nil
	}
	text, changed := e.text()
	pieces := split(text)
	out := make([]agentwire.Line, len(pieces))
	for i, p := range pieces {
		out[i] = agentwire.Line{TS: e.ts, N: e.seq*maxPieces + i, Stream: agentwire.StreamJournal, Text: p, Level: level,
			Masked: changed}
	}
	name := e.source()
	return Source{ID: agentwire.JournalIDPrefix + name, Name: name}, out
}

// text is the message without its secrets. Command lines go as a whole: a password in them has no shape of its own.
func (e *entry) text() (text string, changed bool) {
	text, _ = collect.Redact(string(e.Message))
	if e.Identifier == "sudo" || e.Comm == "sudo" {
		text = maskSudo(text)
	}
	text = commandRE.ReplaceAllLiteralString(text, "COMMAND="+masked) // not only sudo's: pkexec logs its command too, at crit
	if e.Identifier == "systemd" || e.Comm == "systemd" {
		text = describedRE.ReplaceAllString(text, "${1}"+masked)
	}
	if e.Transport == "audit" {
		text = proctitleRE.ReplaceAllLiteralString(text, "proctitle="+masked)
	}
	return text, text != string(e.Message)
}

// maskSudo masks what sudo logs besides COMMAND=: the variables set for the command, and the rest of a message over
// about 980 bytes, which comes in entries of its own without a COMMAND=.
func maskSudo(text string) string {
	const env, command, continued = " ENV=", " ; COMMAND=", "(command continued)"
	if before, rest, found := strings.Cut(text, env); found {
		text = before + env + masked
		if strings.Contains(rest, command) {
			text += command
		}
	}
	if before, _, found := strings.Cut(text, continued); found {
		text = before + continued + " " + masked
	}
	return text
}

// level weighs the priority against what the text says of itself. A structured level wins either way: what a daemon
// writes to stderr all gets the same priority. A bare word only raises. Neither counts behind other text, where a client
// picks the words ("Invalid user [ERROR] from …" is info, "… for invalid user level=debug" stays an error). The kernel's
// text never counts: it reports a hung task at err as "INFO: task … blocked".
//
// Read from the message as it was written: masking may end a JSON line early.
func (e *entry) level() string {
	level := e.priorityLevel()
	if e.Transport == "kernel" {
		return level
	}
	if named, structured := linelevel.Stated(string(e.Message)); structured || linelevel.Above(named, level) {
		return named
	}
	return level
}

func (e *entry) priorityLevel() string {
	switch e.Priority {
	case "0", "1", "2", "3":
		return linelevel.Error
	case "4":
		return linelevel.Warn
	case "7":
		return linelevel.Debug
	}
	return linelevel.Info
}

// source is the name the entry's lines go by. It must be one of few: the hub keeps a cursor for each.
func (e *entry) source() string {
	unit := string(e.Unit)
	switch {
	case e.Transport == "kernel":
		return "kernel"
	// A scope is one login or container: a new name each time, too.
	case unit != "" && !strings.HasSuffix(unit, ".scope") && !generatedRE.MatchString(unit):
		return cut(template(unit), maxName)
	}
	for _, name := range []field{e.Identifier, e.Comm} {
		if identRE.MatchString(string(name)) {
			return string(name)
		}
	}
	return "journal"
}

// template cuts the instance from a unit's name: some are new with every start (systemd-coredump@3-12-0.service).
func template(unit string) string {
	at, dot := strings.IndexByte(unit, '@'), strings.LastIndexByte(unit, '.')
	if at < 0 || dot < at {
		return unit
	}
	return unit[:at+1] + unit[dot:]
}

// split cuts text into lines the hub takes, at most maxPieces; the rest is dropped.
func split(text string) []string {
	if len(text) <= agentwire.MaxLineBytes {
		return []string{text}
	}
	var out []string
	for text != "" && len(out) < maxPieces {
		p := cut(text, agentwire.MaxLineBytes)
		out = append(out, strings.Clone(p)) // of a huge message only this waits in the buffer
		text = text[len(p):]
	}
	return out
}

// cut returns at most limit bytes of s, valid UTF-8, and does not split a rune.
func cut(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	for !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit]
}
