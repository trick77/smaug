package collect

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/trick77/ship/kit/logging"

	"github.com/trick77/smaug/internal/agentwire"
)

var (
	// ownTokenRE is the token shapes kit does not know: Smaug's own (agt_, api_) and Flow's. Exact lengths, so an
	// identifier that merely starts so stays. 43 characters of base64url for 32 bytes never end in - or _, hence \b.
	ownTokenRE = regexp.MustCompile(`(?:(?:agt|api)_[A-Za-z0-9_\-]{43}|flow_[a-z2-7]{52})\b`)
	// breakRE is an escaped line end or tab, as a quoted text log has them, and a terminal's colour code.
	breakRE = regexp.MustCompile(`\\[nrt]|\x1b\[[0-9;]*m`)
	// stringRE is a string literal of valid JSON.
	stringRE = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)
)

// redact masks what looks like a secret in a line's text before it leaves the host. A shape it does not know passes,
// and so does a secret the runtime cut in two (runtimePiece).
//
// In a JSON line each string is masked on its own: a password in a URL may hold a quote, so over the whole line the
// match could run on to an @ in a later field and merge the two. All but the masked strings stays as written.
//
// The result stays within agentwire.MaxLineBytes: the hub stores a longer ECS line raw, its level and fields lost.
func redact(text string) string {
	masked := redactLine(text)
	if len(masked) > agentwire.MaxLineBytes {
		masked = strings.ReplaceAll(masked, logging.Redacted, "*") // no secret is shorter
	}
	return masked
}

func redactLine(text string) string {
	if !strings.HasPrefix(strings.TrimLeft(text, " \t"), "{") || !json.Valid([]byte(text)) {
		return redactText(text)
	}
	return stringRE.ReplaceAllStringFunc(text, func(literal string) string {
		var s string
		if json.Unmarshal([]byte(literal), &s) != nil {
			return literal // not reached: the line is valid
		}
		masked := redactText(s)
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
func redactText(s string) string {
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
	return ownTokenRE.ReplaceAllLiteralString(s, logging.Redacted)
}
