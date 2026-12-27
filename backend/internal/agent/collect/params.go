package collect

import (
	"strings"

	"github.com/trick77/ship/kit/logging"
)

// secretParams is the URL parameters whose value is masked, in lower case without - and _: apiKey, api_key and API-KEY
// are one name. isSecretParam has rules for password, secret and apikey besides; none for token: page tokens are
// harmless.
var secretParams = nameSet(
	// Sign-in: OAuth, OIDC, SAML, CAS, one-time codes
	"code state nonce token accesstoken refreshtoken idtoken idtokenhint clientassertion codeverifier devicecode "+
		"usercode oauthtoken oauthverifier oauthsignature samlresponse assertion ticket jwt otp totp",
	// Keys and passwords
	"key apitoken accesskey secretkey secretaccesskey subscriptionkey privatekey consumerkey auth authkey authtoken "+
		"bearertoken authorization pass pass1 pass2 passwd passcode passphrase pwd credentials",
	// Signed URLs
	"sig signature xamzsignature xamzsecuritytoken xgoogsignature",
	// Sessions, forms, mailed links
	"session sessionid sessiontoken sid phpsessid jsessionid sesskey csrf csrftoken xsrftoken csrfmiddlewaretoken "+
		"requesttoken authenticitytoken wpnonce ajaxnonce logintoken remembertoken resettoken resetpasswordtoken "+
		"confirmationtoken verificationtoken verifytoken invitationtoken unlocktoken",
	// Moodle, GitLab, Plex
	"wstoken privatetoken feedtoken rsstoken jobtoken xplextoken",
)

// maxParamName is longer than any name in secretParams.
const maxParamName = 32

// sessionPathParam is the one secret looked for in a path: servlet containers put it there without cookies.
const sessionPathParam = "jsessionid"

// maxDepth is how often a URL's characters may be encoded: %26 is 1, %2526 is 2.
const maxDepth = 3

// textKind is what a paramScanner reads.
type textKind int

const (
	plainText  textKind = iota
	jsonString          // a decoded string of a JSON line
	jsonLine            // a JSON line as written: finds a secret wherever its decoded strings have one, for mayMask
)

// redactParams masks the values of secret URL parameters in s.
func redactParams(s string, kind textKind) string {
	if !hasEquals(s) {
		return s
	}
	p := newParamScanner(s, kind)
	start, end, ok := p.next()
	if !ok {
		return s
	}
	var b strings.Builder
	done := 0
	for ; ok; start, end, ok = p.next() {
		b.WriteString(s[done:start])
		b.WriteString(logging.Redacted)
		done = end
	}
	b.WriteString(s[done:])
	return b.String()
}

// paramScanner finds the secret parameters of a text, in one pass: its cost is linear in the text.
//
// A parameter follows ?, & or #, within a query also ;. A name at the start of a word counts only with an & behind its
// value, as a bare query or a form body has it, or as the whole of a JSON string: key=value alone is logfmt or prose.
type paramScanner struct {
	s       string
	kind    textKind
	i       int
	inQuery bool // behind a separator, in the same word
	quote   byte // the ' or ` that opened the word, or 0
	inName  bool // the character before belongs to a name
	// noAmp is up to where no & comes, by the depth of the value's =: no name before it needs another look.
	noAmp [maxDepth + 1]int
	steps int // characters looked at for a value's end, for the test of the linear cost
}

func newParamScanner(s string, kind textKind) paramScanner {
	return paramScanner{s: s, kind: kind, i: firstParamWord(s, kind)}
}

// hasEquals reports whether s has an =, however spelled, or may have. Most lines have none, and need no scanner.
func hasEquals(s string) bool {
	return strings.IndexByte(s, '=') >= 0 || strings.IndexByte(s, '%') >= 0 || strings.Contains(s, `\u00`)
}

// firstParamWord is the start of the first word that may hold a parameter, len(s) without one: IndexByte is far faster
// than the scanner.
func firstParamWord(s string, kind textKind) int {
	first := len(s)
	if kind != plainText {
		if i := strings.IndexByte(s, '='); i >= 0 {
			first = i
		}
	}
	for _, c := range [...]byte{'?', '&', '#', ';', '%'} {
		if i := strings.IndexByte(s[:first], c); i >= 0 {
			first = i
		}
	}
	if i := strings.Index(s[:first], `\u00`); i >= 0 {
		first = i
	}
	if first == len(s) {
		return first
	}
	return strings.LastIndexByte(s[:first], ' ') + 1
}

// next is where the next secret value starts and ends. An empty value is none.
func (p *paramScanner) next() (start, end int, ok bool) {
	for p.i < len(p.s) {
		if (p.inQuery || p.inName) && isNameByte(p.s[p.i]) {
			p.i++ // the default below, for most characters without a call
			p.inName = true
			continue
		}
		at := p.i
		c, n, _ := charAt(p.s, at)
		p.i += n
		switch {
		case endsURL(c), c == p.quote:
			p.inQuery, p.quote, p.inName = false, 0, false
			continue
		case c == '\'', c == '`':
			if !p.inQuery && !p.inName {
				p.quote = c
			}
			p.inName = false
			continue
		case c == '?', c == '&', c == '#':
			p.inQuery = true
		case c == ';':
		case !p.inQuery && !p.inName && isNameByte(c):
			p.i = at
		default:
			p.inName = isNameByte(c) || c == '.'
			continue
		}

		name := paramNameAt(p.s, p.i, p.inQuery)
		inPath := c == ';' && name.session
		if c == ';' && !p.inQuery && !inPath {
			p.inName = false
			continue
		}
		p.i, p.inName = name.end, true
		if !name.secret {
			continue
		}
		bare := !p.inQuery && !inPath
		if bare && name.value < p.noAmp[name.depth] {
			continue
		}
		end, amp := p.valueEnd(name.value, name.depth, inPath)
		if bare && !amp && !p.isWholeString(at, end) {
			p.noAmp[name.depth] = end
			continue
		}
		if end > name.value {
			p.i = end
			return name.value, end, true
		}
	}
	return 0, 0, false
}

// isWholeString reports whether [from, end) is all of a JSON string.
func (p *paramScanner) isWholeString(from, end int) bool {
	switch p.kind {
	case jsonString:
		return from == 0 && end == len(p.s)
	case jsonLine:
		return from > 0 && p.s[from-1] == '"' && end < len(p.s) && p.s[end] == '"'
	}
	return false
}

// valueEnd is the end of the value that starts at from, and whether an & ends it. A value behind %3D belongs to a URL
// within a parameter and ends at %26 and %23 too; behind = these are part of it: depth is that of the =. One in a path
// ends at the query.
//
// Passwords hold ', ` and ;, so these end a value only where they must be the text's: the quote that closes the word, a
// ; with the next parameter behind it. So does \n: once a JSON string is decoded, its line ends are none of these.
func (p *paramScanner) valueEnd(from, depth int, inPath bool) (end int, amp bool) {
	for i := from; i < len(p.s); {
		p.steps++
		c, n, d := charAt(p.s, i)
		switch {
		case d > depth, c == '\n' && n == 2 && p.kind == jsonString:
		case c == '&':
			return i, true
		case c == '#', endsURL(c), c == p.quote, c == '?' && inPath,
			c == ';' && paramNameAt(p.s, i+n, true).value > 0:
			return i, false
		}
		i += n
	}
	return len(p.s), false
}

// paramName is a parameter's name in a text.
type paramName struct {
	end     int // behind the name
	value   int // behind its =, 0 without a name or =
	depth   int // of the =
	secret  bool
	session bool // it is sessionPathParam
}

// paramNameAt reads the name that starts at from. Of user[password], and in a query of user.password, the innermost
// segment counts, of token[] token.
func paramNameAt(s string, from int, inQuery bool) paramName {
	var folded [maxParamName]byte // the segment's last characters
	n, cut, opened := 0, false, false
	for i := from; i < len(s); {
		c, size, depth := s[i], 1, 0
		if !isNameByte(c) { // most are, and charAt is not inlined
			c, size, depth = charAt(s, i)
		}
		switch {
		case c == '[', inQuery && (c == '.' || c == ':' || c == '$'):
			opened = true
		case c == ']', c == '_', c == '-':
		case isNameByte(c):
			if opened {
				n, cut, opened = 0, false, false
			}
			if n == len(folded) {
				copy(folded[:], folded[1:])
				n, cut = n-1, true
			}
			if 'A' <= c && c <= 'Z' {
				c += 'a' - 'A'
			}
			folded[n] = c
			n++
		case c == '=' && i > from:
			return paramName{i, i + size, depth, isSecretParam(folded[:n], cut), string(folded[:n]) == sessionPathParam}
		default:
			return paramName{end: i}
		}
		i += size
	}
	return paramName{end: len(s)}
}

// isSecretParam looks a folded name up, without allocation; cut: only its end is given. Any name ending in password,
// secret or apikey is secret, also numbered or as a form's second field (password2, password_confirmation).
func isSecretParam(folded []byte, cut bool) bool {
	if !cut && secretParams[string(folded)] {
		return true
	}
	if len(folded) < len("secret") { // the shortest ending
		return false
	}
	for len(folded) > 0 && '0' <= folded[len(folded)-1] && folded[len(folded)-1] <= '9' {
		folded = folded[:len(folded)-1]
	}
	name := string(folded)
	for _, second := range [...]string{"confirm", "confirmation", "repeat"} {
		name = strings.TrimSuffix(name, second)
	}
	return strings.HasSuffix(name, "password") || strings.HasSuffix(name, "secret") || strings.HasSuffix(name, "apikey")
}

// charAt reads the character at i, however it is spelled, and the bytes it takes: \u0026 as in a text that quotes JSON,
// at any depth of quoting, &amp; as in markup, \n for a line end, a whole colour code for its ESC. depth is above 0 for
// one of a URL's own characters written as %26, thus part of a URL within a URL. Any other %XX is just a %.
func charAt(s string, i int) (c byte, size, depth int) {
	switch s[i] {
	case '&':
		for _, amp := range [...]string{"&amp;", "&#38;", "&#038;"} {
			if strings.HasPrefix(s[i:], amp) {
				return '&', len(amp), 0
			}
		}
	case '%':
		hex, depth := i+1, 1
		for depth < maxDepth && strings.HasPrefix(s[hex:], "25") {
			hex, depth = hex+2, depth+1
		}
		if hex+1 < len(s) {
			switch c := unhex(s[hex])<<4 | unhex(s[hex+1]); c {
			case '&', '?', '=', '#', ';', '[', ']', '_', '-', ':', '$':
				return c, hex + 2 - i, depth
			}
		}
	case '\\':
		next := i + 1
		for next < len(s) && s[next] == '\\' {
			next++
		}
		if next == len(s) {
			return '\\', next - i, 0
		}
		switch e := s[next]; {
		case e == '"', e == '\'':
			return e, next + 1 - i, 0
		case next == i+1 && (e == 'n' || e == 'r' || e == 't'): // \\n is a backslash and an n
			return '\n', 2, 0
		case next+4 < len(s) && s[next:next+3] == "u00" && isHex(s[next+3]) && isHex(s[next+4]):
			if c = unhex(s[next+3])<<4 | unhex(s[next+4]); c == esc {
				return c, next + 5 - i + colourLen(s[next+5:]), 0
			}
			return c, next + 5 - i, 0
		}
		return '\\', next - i, 0
	case esc:
		return esc, 1 + colourLen(s[i+1:]), 0
	}
	return s[i], 1, 0
}

const esc = 0x1b

// colourLen is the length of a colour code's rest at the start of s, 0 without one: its m must not join a name.
func colourLen(s string) int {
	if !strings.HasPrefix(s, "[") {
		return 0
	}
	i := 1
	for i < len(s) && ('0' <= s[i] && s[i] <= '9' || s[i] == ';') {
		i++
	}
	if i == len(s) || s[i] != 'm' {
		return 0
	}
	return i + 1
}

// endsURL reports whether c cannot stand in a URL: control characters (a colour code's ESC too), a space, a ", < and >.
// A ' and a ` can.
func endsURL(c byte) bool {
	return c <= ' ' || c == '"' || c == '<' || c == '>' || c == 0x7f
}

func isNameByte(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '_' || c == '-'
}

func isHex(c byte) bool {
	return '0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F'
}

// unhex is the value of a hex digit, 0 for any other byte.
func unhex(c byte) byte {
	switch {
	case '0' <= c && c <= '9':
		return c - '0'
	case 'a' <= c && c <= 'f':
		return c - 'a' + 10
	case 'A' <= c && c <= 'F':
		return c - 'A' + 10
	}
	return 0
}

func nameSet(lists ...string) map[string]bool {
	set := map[string]bool{}
	for _, list := range lists {
		for _, name := range strings.Fields(list) {
			set[name] = true
		}
	}
	return set
}
