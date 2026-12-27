package ingest

import (
	"regexp"
	"strings"

	"github.com/trick77/smaug/internal/logdb"
	"github.com/trick77/smaug/internal/pattern"
)

const (
	// levelScan is how far into a line its level is looked for.
	levelScan = 200
	// colouredScan is what of the line is cleaned of colour codes for that.
	colouredScan = 2 * levelScan
)

// accessDate is the date of the common log format, as Traefik, nginx and Apache write it, or HAProxy's with milliseconds.
var accessDate = regexp.MustCompile(`\[\d{2}/[A-Z][a-z]{2}/\d{4}:\d{2}:\d{2}:\d{2}[ .]`)

// rawLevel finds the level a line without the common log format names at its beginning, by logdb's name for it, or "".
// The first one wins. Nothing behind a quote counts: there stands what others wrote, a URL or a message.
func rawLevel(text string) string {
	level := firstLevel(levelHead(text))
	// The user name of an access log stands before the first quote, a client picks it, and it may be long.
	if level != "" && accessDate.MatchString(text) {
		return ""
	}
	return level
}

// levelHead is the part of the line a level may stand in, without colour codes and without a word cut in two.
func levelHead(text string) string {
	head := pattern.Printable(text[:min(len(text), colouredScan)])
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
			return logdb.LevelInfo.String()
		}
	}
	return levelNamed(word)
}

// levelNamed knows the words in capitals only: in small letters they are part of a sentence.
func levelNamed(word string) string {
	level := logdb.LevelNone
	switch word {
	case "TRACE", "TRC", "DEBUG", "DBG":
		level = logdb.LevelDebug
	case "INFO", "INF", "NOTICE":
		level = logdb.LevelInfo
	case "WARN", "WARNING", "WRN":
		level = logdb.LevelWarn
	case "ERROR", "ERR", "FATAL", "FTL", "PANIC", "CRITICAL", "CRIT", "ALERT", "EMERG":
		level = logdb.LevelError
	}
	return level.String()
}

func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

// lettersEnd returns the end of the run of ASCII letters at i.
func lettersEnd(s string, i int) int {
	for i < len(s) && isLetter(s[i]) {
		i++
	}
	return i
}
