package collect

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/trick77/ship/kit/logging"

	"github.com/trick77/smaug/internal/agentwire"
)

// ownTokens is the token shapes kit does not know: Smaug's own (agt_, api_) and Flow's. Exact lengths, so an identifier
// that merely starts so stays. Both ownTokenRE and mayMask read it: a new shape goes here.
var ownTokens = []struct {
	prefix string // literal, of ASCII letters, digits, _ and - only (mayMask)
	rest   string // regexp
}{
	{"agt_", `[A-Za-z0-9_\-]{43}`},
	{"api_", `[A-Za-z0-9_\-]{43}`},
	{"flow_", `[a-z2-7]{52}`},
}

var (
	ownTokenRE = compileOwnTokens()
	// breakRE is an escaped line end or tab, as a quoted text log has them, and a terminal's colour code.
	breakRE = regexp.MustCompile(`\\[nrt]|\x1b\[[0-9;]*m`)
	// stringRE is a string literal of valid JSON.
	stringRE = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)
)

// compileOwnTokens is the regexp of ownTokens. 43 characters of base64url for 32 bytes never end in - or _, hence \b.
func compileOwnTokens() *regexp.Regexp {
	patterns := make([]string, len(ownTokens))
	for i, tok := range ownTokens {
		patterns[i] = regexp.QuoteMeta(tok.prefix) + tok.rest
	}
	return regexp.MustCompile(`(?:` + strings.Join(patterns, "|") + `)\b`)
}

// redact masks what looks like a secret in a line's text before it leaves the host. A shape it does not know passes,
// and so does a secret the runtime cut in two (runtimePiece).
//
// In a JSON line each string is masked on its own: a password in a URL may hold a quote, so over the whole line the
// match could run on to an @ in a later field and merge the two. All but the masked strings stays as written.
//
// The result stays within agentwire.MaxLineBytes: the hub stores a longer ECS line raw, its level and fields lost.
//
// changed reports whether the result differs from text.
func redact(text string) (masked string, changed bool) {
	if !mayMask(text) {
		return text, false
	}
	masked = redactSlow(text)
	return masked, masked != text
}

// mayMask reports whether redactSlow could change text, a line of at most agentwire.MaxLineBytes. False is a promise,
// true is none. Most lines hold no secret: this spares them the regexps, without allocation.
//
// breakRE needs no look here: it only cuts the text into pieces for kit, and MayRedact speaks for every substring.
func mayMask(text string) bool {
	if logging.MayRedact(text) {
		return true
	}
	for i := range ownTokens {
		if strings.Contains(text, ownTokens[i].prefix) {
			return true
		}
	}
	if hasEquals(text) {
		kind := plainText
		if startsJSON(text) {
			kind = jsonLine
		}
		p := newParamScanner(text, kind)
		if _, _, ok := p.next(); ok {
			return true
		}
	}
	return hidesTrigger(text)
}

// hidesTrigger reports whether text has an escape that may hide a trigger. In JSON the decoded strings are masked:
//   - \u and \/ can spell a trigger's character;
//   - \\ can become the start of an escape the parameter scanner reads (\\n is a \n once decoded);
//   - the letter of \b and \f would stand before a parameter's name.
//
// The others (\" \n \r \t) end a URL for the scanner in either form, and no other trigger has their character.
func hidesTrigger(text string) bool {
	for i := strings.IndexByte(text, '\\'); i >= 0 && i+1 < len(text); {
		switch text[i+1] {
		case 'u', '/', '\\', 'b', 'f':
			return true
		}
		next := strings.IndexByte(text[i+2:], '\\')
		if next < 0 {
			break
		}
		i += 2 + next
	}
	return false
}

// redactSlow is redact without the shortcut.
func redactSlow(text string) string {
	masked := redactLine(text)
	if len(masked) > agentwire.MaxLineBytes {
		masked = strings.ReplaceAll(masked, logging.Redacted, "*") // no secret is shorter
	}
	return masked
}

func startsJSON(text string) bool { return strings.HasPrefix(strings.TrimLeft(text, " \t"), "{") }

func redactLine(text string) string {
	if !startsJSON(text) || !json.Valid([]byte(text)) {
		return redactText(text, plainText)
	}
	return stringRE.ReplaceAllStringFunc(text, func(literal string) string {
		var s string
		if json.Unmarshal([]byte(literal), &s) != nil {
			return literal // not reached: the line is valid
		}
		masked := redactText(s, jsonString)
		if masked == s {
			return literal
		}
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(masked) // a string into memory: cannot fail
		return strings.TrimSuffix(b.String(), "\n")
	})
}

// redactText masks s as a whole first: a URL's password may hold what breakRE finds. Then what stands between breaks:
// kit's shapes start at a word boundary, and the n of an escaped line end or the m of a colour code is none. Kit goes
// before the own tokens: a mask at the start of a URL's userinfo looks like an IPv6 host to it, and the password stays.
// URL parameters come last: a password may hold ?key=, and masking from there would take the @ kit looks for.
func redactText(s string, kind textKind) string {
	s = logging.Redact(s)
	if breaks := breakRE.FindAllStringIndex(s, -1); breaks != nil {
		var b strings.Builder
		from := 0
		for _, br := range breaks {
			b.WriteString(logging.Redact(s[from:br[0]]))
			b.WriteString(s[br[0]:br[1]])
			from = br[1]
		}
		b.WriteString(logging.Redact(s[from:]))
		s = b.String()
	}
	return redactParams(ownTokenRE.ReplaceAllLiteralString(s, logging.Redacted), kind)
}
