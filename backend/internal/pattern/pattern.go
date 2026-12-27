// Package pattern turns a log message into a template: what varies from line to line is masked, so lines of the same
// kind share one template and one ID. Mask and ID are pure; the Registry holds which IDs the hub knows.
package pattern

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"net/netip"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// Placeholder stands for a masked variable.
	Placeholder = "<*>"
	// MaxTemplate is the longest template in bytes.
	MaxTemplate = 512
	// MaxPerApp is how many patterns with a level one app may have, and how many without. The rest goes to its overflow
	// pattern.
	MaxPerApp = 2000
	// OverflowTemplate is the text of an app's overflow pattern.
	OverflowTemplate = "(more than 2,000 patterns, not told apart)"
)

// maxToken is how far the expressions and the IPv6 check look ahead. It keeps the cost per token constant: regexp's
// setup grows with the input it is given.
const maxToken = 64

// maxUnit is how many letters glued to an integer still count as its unit.
const maxUnit = 4

// All are anchored and see at most maxToken bytes. A longer alternative stands first: the leftmost one wins.
var (
	timeRE = regexp.MustCompile(`^(?:` +
		`(?:\d{4}-\d{2}-\d{2}|\d{4}/\d{2}/\d{2})(?:(?:[Tt]| +)` + clock + `)?` +
		`|` + clockSeconds +
		`|(?:Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec) +\d{1,2} +` + clockSeconds +
		`)\b`)
	ipv4RE     = regexp.MustCompile(`^\d{1,3}(?:\.\d{1,3}){3}(?::\d{1,5})?\b`)
	durationRE = regexp.MustCompile(`^[+-]?\d+(?:\.\d+)?(?: ?` + unit + `|` + unit + `(?:\d+(?:\.\d+)?` + unit + `)+)\b`)
	numberRE   = regexp.MustCompile(`^[+-]?\d+(?:\.\d+)*(?:[eE][+-]?\d+)?\b%?`)
)

const (
	zone         = `(?:[.,]\d+)?(?:[Zz]| ?[+-]\d{2}:?\d{2})?(?: UTC)?`
	clock        = `\d{2}:\d{2}(?::\d{2})?` + zone
	clockSeconds = `\d{1,2}:\d{2}:\d{2}` + zone
	unit         = `(?:ns|us|µs|μs|ms|s|m|h)` // both micro signs: U+00B5 and U+03BC
)

// Mask replaces the variables of a message by Placeholder. It reads msg once, left to right, and stops as soon as the
// template is full.
func Mask(msg string) string {
	msg = Printable(msg)
	m := masker{s: msg}
	out := make([]byte, 0, min(len(msg), MaxTemplate)+maxToken)
	space := false
	for i := 0; i < len(msg) && len(out) <= MaxTemplate; {
		r, size := utf8.DecodeRuneInString(msg[i:])
		if unicode.IsSpace(r) {
			space = true
			i += size
			continue
		}
		if space && len(out) > 0 {
			out = append(out, ' ')
		}
		space = false

		if end := m.variable(i); end > i {
			if !bytes.HasSuffix(out, []byte(Placeholder)) {
				out = append(out, Placeholder...)
			}
			i = end
			continue
		}
		// A word is kept as a whole, so digits inside it are never looked at.
		end := max(m.word(i), i+size)
		out = append(out, msg[i:min(end, i+MaxTemplate+utf8.UTFMax)]...)
		i = end
	}
	return strings.TrimRightFunc(cut(string(out)), unicode.IsSpace)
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

// cut shortens s to MaxTemplate bytes, not inside a rune.
func cut(s string) string {
	if len(s) <= MaxTemplate {
		return s
	}
	n := MaxTemplate
	for n > MaxTemplate-utf8.UTFMax && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// masker finds the variables of one message. The two marks remember a search that failed, without them a message full
// of open quotes or dashes would take quadratic time.
type masker struct {
	s        string
	noPath   int     // no path starts before this offset
	unclosed [2]bool // no closing " or ' is left
}

// variable returns the end of the variable that starts at i, or i. The caller never asks inside a word.
func (m *masker) variable(i int) int {
	s, c := m.s, m.s[i]
	digit := isDigit(c)
	signed := (c == '-' || c == '+') && i+1 < len(s) && isDigit(s[i+1]) && !m.afterWord(i)

	if digit || c >= 'A' && c <= 'S' {
		if end := m.match(timeRE, i); end > i {
			return end
		}
	}
	if isHex(c) || c == ':' {
		if end := m.uuid(i); end > i {
			return end
		}
		if end := m.ipv6(i); end > i {
			return end
		}
	}
	if digit {
		if end := m.match(ipv4RE, i); end > i {
			return end
		}
	}
	if isHex(c) {
		if end := m.hex(i); end > i {
			return end
		}
	}
	if digit || signed {
		if end := m.match(durationRE, i); end > i {
			return end
		}
		number := m.match(numberRE, i)
		if end := m.glued(i); end > number { // else an exponent or a percent sign: 5e+3, 1.5%
			return max(end, m.path(i)) // 4k/a.mp4 is a path
		}
		if number > i {
			return number
		}
	}
	if c == '"' || c == '\'' {
		return m.quoted(i)
	}
	return m.path(i)
}

func (m *masker) match(re *regexp.Regexp, i int) int {
	loc := re.FindStringIndex(m.s[i:min(i+maxToken, len(m.s))])
	if loc == nil || m.wordAt(i+loc[1]) { // \b knows only ASCII
		return i
	}
	return i + loc[1]
}

func (m *masker) uuid(i int) int {
	const size = 36
	if i+size > len(m.s) || m.s[i+8] != '-' {
		return i
	}
	for j := range size {
		c := m.s[i+j]
		if j == 8 || j == 13 || j == 18 || j == 23 {
			if c != '-' {
				return i
			}
		} else if !isHex(c) {
			return i
		}
	}
	if m.wordAt(i + size) {
		return i
	}
	return i + size
}

func (m *masker) ipv6(i int) int {
	if m.s[i] == ':' && m.afterWord(i) { // std::add
		return i
	}
	end, colons := i, 0
	for end < len(m.s) && end-i < maxToken && (isHex(m.s[end]) || m.s[end] == ':' || m.s[end] == '.') {
		if m.s[end] == ':' {
			colons++
		}
		end++
	}
	if colons < 2 || m.wordAt(end) {
		return i
	}
	if _, err := netip.ParseAddr(m.s[i:end]); err == nil {
		return end
	}
	// The sentence's own colon or full stop.
	if last := m.s[end-1]; last == ':' || last == '.' {
		if _, err := netip.ParseAddr(m.s[i : end-1]); err == nil {
			return end - 1
		}
	}
	return i
}

// hex finds 0x… and bare hex of 8 and more characters. All letters may be a word (feedface), all digits are left to the
// numbers, which also take a fraction or a unit; only those too long for maxToken are taken here.
func (m *masker) hex(i int) int {
	end := m.word(i)
	w := m.s[i:end]
	bare := w
	if len(w) > 2 && w[0] == '0' && (w[1] == 'x' || w[1] == 'X') {
		bare = w[2:]
	}
	digits := 0
	for j := range len(bare) {
		if !isHex(bare[j]) {
			return i
		}
		if isDigit(bare[j]) {
			digits++
		}
	}
	if len(bare) < len(w) || len(w) >= 8 && digits > 0 && (digits < len(w) || len(w) >= maxToken) {
		return end
	}
	return i
}

// glued finds a number with its unit: 12MB, 30d, 200OK. An integer takes 1 to maxUnit letters, with anything else behind
// it the word is an identifier. A dotted number is never one, it takes the rest of its word whatever that is: masking
// only a part would leave the other digits in the template.
func (m *masker) glued(i int) int {
	digits := i
	if !isDigit(m.s[i]) { // the sign
		digits++
	}
	digits = m.digits(digits)
	dotted := false
	for digits+1 < len(m.s) && m.s[digits] == '.' && isDigit(m.s[digits+1]) {
		digits, dotted = m.digits(digits+1), true
	}
	if dotted {
		return m.word(digits)
	}
	end, letters := digits, 0
	for end < len(m.s) {
		r, size := utf8.DecodeRuneInString(m.s[end:])
		if !isWord(r) {
			break
		}
		if letters++; letters > maxUnit || !unicode.IsLetter(r) {
			return i
		}
		end += size
	}
	if letters == 0 {
		return i
	}
	return end
}

// digits returns the end of the run of ASCII digits at i.
func (m *masker) digits(i int) int {
	for i < len(m.s) && isDigit(m.s[i]) {
		i++
	}
	return i
}

// quoted finds "…" and '…', a backslash escapes. An apostrophe inside a word neither opens nor closes.
func (m *masker) quoted(i int) int {
	q, k := m.s[i], 0
	if q == '\'' {
		k = 1
	}
	if m.unclosed[k] || k == 1 && m.afterWord(i) || i > 0 && m.s[i-1] == '\\' {
		return i
	}
	for j := i + 1; j < len(m.s); j++ {
		switch {
		case m.s[j] == '\\':
			j++
		case m.s[j] == q && (k == 0 || !m.wordAt(j+1)):
			return j + 1
		}
	}
	m.unclosed[k] = true
	return i
}

// path finds a URL or a path of two and more segments.
func (m *masker) path(i int) int {
	if end := m.url(i); end > i {
		return end
	}
	if i < m.noPath || !m.wordAt(i) && !strings.ContainsRune("/.~", rune(m.s[i])) {
		return i
	}
	end, segments, inSegment := i, 0, false
	for end < len(m.s) {
		r, size := utf8.DecodeRuneInString(m.s[end:])
		if r == '/' {
			inSegment = false
		} else if isWord(r) || strings.ContainsRune(".-~+@%", r) {
			if !inSegment {
				segments++
			}
			inSegment = true
		} else {
			break
		}
		end += size
	}
	if segments < 2 {
		m.noPath = end
		return i
	}
	return i + len(strings.TrimRight(m.s[i:end], "."))
}

func (m *masker) url(i int) int {
	host := m.word(i)
	if host == i || !strings.HasPrefix(m.s[host:], "://") {
		return i
	}
	host += len("://")
	n := strings.IndexFunc(m.s[host:], func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune("\"'<>`", r)
	})
	if n < 0 {
		n = len(m.s) - host
	}
	// Punctuation at the end belongs to the sentence.
	n = len(strings.TrimRight(m.s[host:host+n], ".,;:!?)]}\\"))
	if n == 0 {
		return i
	}
	return host + n
}

// word returns the end of the run of letters, digits and underscores at i.
func (m *masker) word(i int) int {
	for i < len(m.s) {
		r, size := utf8.DecodeRuneInString(m.s[i:])
		if !isWord(r) {
			break
		}
		i += size
	}
	return i
}

func (m *masker) wordAt(i int) bool {
	r, _ := utf8.DecodeRuneInString(m.s[i:])
	return isWord(r)
}

func (m *masker) afterWord(i int) bool {
	r, _ := utf8.DecodeLastRuneInString(m.s[:i])
	return isWord(r)
}

func isWord(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func isHex(c byte) bool { return isDigit(c) || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F' }

// ID is the stable identity of a pattern: 16 hex characters.
func ID(app, level, template string, raw bool) string {
	r := "0"
	if raw {
		r = "1"
	}
	return hash(app + "\x00" + level + "\x00" + template + "\x00" + r)
}

// Overflow is the ID of the pattern that takes an app's lines beyond MaxPerApp. Its input starts with a byte no UTF-8
// text holds, so it is never the input of an ID.
func Overflow(app string) string { return hash("\xff" + app) }

func hash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}
