// Package linelevel says which level a log line names. Hub and agent share it, so it imports only the standard library.
package linelevel

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"io"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The canonical names of the levels.
const (
	Debug = "debug"
	Info  = "info"
	Warn  = "warn"
	Error = "error"
)

const (
	// levelScan is how far into a line its level is looked for.
	levelScan = 200
	// colouredScan is what of the line is cleaned of colour codes for that.
	colouredScan = 2 * levelScan
)

// levelNames are the spellings of each level, its canonical name first.
var levelNames = [...][]string{
	{Debug},
	{Info},
	{Warn, "warning"},
	{Error, "err", "fatal", "critical", "panic"},
}

// accessDate is the date of the common log format, as Traefik, nginx and Apache write it, or HAProxy's with milliseconds.
var accessDate = regexp.MustCompile(`\[\d{2}/[A-Z][a-z]{2}/\d{4}:\d{2}:\d{2}:\d{2}[ .]`)

// Named is the canonical name of a log.level value, whatever its case, "" when unknown.
func Named(name string) string {
	for _, names := range levelNames {
		if slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, name) }) {
			return names[0]
		}
	}
	return ""
}

// Spellings are the values Named gives this canonical name for, itself first. For reading only.
func Spellings(level string) []string {
	for _, names := range levelNames {
		if names[0] == level {
			return names
		}
	}
	return nil
}

// Raw finds the level a line without the common log format names at its beginning, by its canonical name, or "".
// The first one wins. Nothing behind a quote counts: there stands what others wrote, a URL or a message.
func Raw(text string) string {
	level := firstLevel(levelHead(text))
	// The user name of an access log stands before the first quote, a client picks it, and it may be long.
	if level != "" && accessDate.MatchString(text) {
		return ""
	}
	return level
}

// levelHead is the part of the line a level may stand in, without colour codes and without a word cut in two.
func levelHead(text string) string {
	head := Printable(text[:min(len(text), colouredScan)])
	if len(text) > colouredScan || len(head) > levelScan {
		end := min(len(head), levelScan)
		for end > 0 && isLetter(head[end-1]) {
			end--
		}
		head = head[:end]
	}
	// logfmt quotes a time with a colon in it, and the time stands first.
	if rest, ok := strings.CutPrefix(head, `time="`); ok {
		if _, rest, ok = strings.Cut(rest, `"`); ok {
			return rest
		}
	}
	return head
}

func firstLevel(s string) string {
	before := byte(' ')
	for i := 0; i < len(s); {
		c := s[i]
		if c == '"' || c == '\'' {
			return ""
		}
		if !isLetter(c) || !strings.ContainsRune(" \t[(|<", rune(before)) {
			before = c
			i++
			continue
		}
		end := lettersEnd(s, i)
		if level := levelAt(s, i, end, before); level != "" {
			return level
		}
		before = s[end-1]
		i = end
	}
	return ""
}

// levelAt is the level the word s[i:end] stands for, given the byte before it.
func levelAt(s string, i, end int, before byte) string {
	word, after := s[i:end], byte(' ')
	if end < len(s) {
		after = s[end]
	}
	switch {
	case after == '=' && (word == "level" || word == "lvl"):
		value := strings.TrimPrefix(s[end+1:], `"`)
		n := lettersEnd(value, 0)
		if n < len(value) && !strings.ContainsRune(" \t\"", rune(value[n])) {
			return ""
		}
		return levelNamed(strings.ToUpper(value[:n]))
	case before == '[' && after == ']':
		return levelNamed(strings.ToUpper(word))
	case !strings.ContainsRune(" \t:|[](),>", rune(after)):
		return ""
	case after == ':':
		switch word { // Postgres
		case "LOG", "STATEMENT", "DETAIL", "HINT":
			return Info
		}
	}
	return levelNamed(word)
}

// levelNamed knows the words in capitals only: in small letters they are part of a sentence.
func levelNamed(word string) string {
	switch word {
	case "TRACE", "TRC", "DEBUG", "DBG":
		return Debug
	case "INFO", "INF", "NOTICE":
		return Info
	case "WARN", "WARNING", "WRN":
		return Warn
	case "ERROR", "ERR", "FATAL", "FTL", "PANIC", "CRITICAL", "CRIT", "ALERT", "EMERG":
		return Error
	}
	return ""
}

func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

// lettersEnd returns the end of the run of ASCII letters at i.
func lettersEnd(s string, i int) int {
	for i < len(s) && isLetter(s[i]) {
		i++
	}
	return i
}

// Printable drops a terminal's control sequences (colours) and the other control characters except whitespace. Left in,
// the m of a colour code is a letter glued to the timestamp behind it, which is then no longer found.
func Printable(s string) string {
	i := strings.IndexFunc(s, isDropped)
	if i < 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i >= 0 {
		b.WriteString(s[:i])
		s = s[controlEnd(s, i):]
		i = strings.IndexFunc(s, isDropped)
	}
	b.WriteString(s)
	return b.String()
}

func isDropped(r rune) bool { return unicode.IsControl(r) && !unicode.IsSpace(r) }

// controlEnd returns the end of the control sequence (ESC [ … final byte) or the single control character at i. A
// sequence the message ends in goes as a whole, of a malformed one only the ESC.
func controlEnd(s string, i int) int {
	_, size := utf8.DecodeRuneInString(s[i:])
	if !strings.HasPrefix(s[i:], "\x1b[") {
		return i + size
	}
	end := i + len("\x1b[")
	for end < len(s) && s[end] >= 0x20 && s[end] <= 0x3f { // parameters and intermediates
		end++
	}
	switch {
	case end == len(s):
		return end
	case s[end] >= 0x40 && s[end] <= 0x7e:
		return end + 1
	}
	return i + size
}

// OfJSON is the canonical level of the log.level member, flat or nested, of a line that is one JSON object, else "".
// The last member wins, but null or an object is no value: so the hub's ingest reads an ECS line too.
func OfJSON(text string) string {
	if !strings.HasPrefix(strings.TrimLeft(text, " \t\r\n"), "{") { // spares plain text the JSON scanner
		return ""
	}
	r := reader{dec: jsontext.NewDecoder(bytes.NewBufferString(text),
		jsontext.AllowDuplicateNames(true), jsontext.AllowInvalidUTF8(true))}
	if !r.object("log.level", "log") {
		return ""
	}
	// One object and nothing behind it, else the line is no JSON as a whole.
	if _, err := r.dec.ReadToken(); !errors.Is(err, io.EOF) {
		return ""
	}
	return r.level
}

// reader looks for the level in one JSON line.
type reader struct {
	dec   *jsontext.Decoder
	buf   []byte // for unescaping
	level string // found so far
}

// object reads the object that comes next: the level from its member levelName, or from the object in its member
// parent ("" = none). It reports false when the line is no JSON.
func (r *reader) object(levelName, parent string) bool {
	if _, err := r.dec.ReadToken(); err != nil { // the opening brace
		return false
	}
	for r.dec.PeekKind() == jsontext.KindString {
		key, err := r.dec.ReadValue()
		if err != nil {
			return false
		}
		r.unquote(key)
		isLevel := string(r.buf) == levelName
		isParent := parent != "" && string(r.buf) == parent
		kind := r.dec.PeekKind()
		ok := false
		switch {
		case isParent && kind == jsontext.KindBeginObject:
			ok = r.object("level", "")
		case isLevel && kind != jsontext.KindBeginObject && kind != jsontext.KindNull:
			ok = r.value()
		default:
			ok = r.dec.SkipValue() == nil
		}
		if !ok {
			return false
		}
	}
	_, err := r.dec.ReadToken() // the closing brace, or what is wrong
	return err == nil
}

// value reads the next value as the level.
func (r *reader) value() bool {
	val, err := r.dec.ReadValue()
	if err != nil {
		return false
	}
	r.level = ""
	if val.Kind() == jsontext.KindString {
		r.unquote(val)
		r.level = Named(string(r.buf))
	}
	return true
}

// unquote puts the content of val, a string the decoder has accepted, into buf.
func (r *reader) unquote(val jsontext.Value) {
	r.buf, _ = jsontext.AppendUnquote(r.buf[:0], val) // the error names invalid UTF-8 or a lone surrogate, replaced by U+FFFD
}
