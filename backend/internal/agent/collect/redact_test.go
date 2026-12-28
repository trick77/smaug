package collect

import (
	"fmt"
	"strings"
	"testing"

	"github.com/trick77/ship/kit/logging"

	"github.com/trick77/smaug/internal/agentwire"
)

var (
	b43 = strings.Repeat("aB3-_", 8) + "xyA"
	b52 = strings.Repeat("ab27", 13)
)

// redact is the name this package's older tests and benchmarks call it by.
var redact = Redact

type redactCase struct{ in, want string }

func redactCases() map[string]redactCase {
	return map[string]redactCase{
		"plain":             {`GET /x 200`, `GET /x 200`},
		"empty":             {``, ``},
		"bearer":            {`auth: Bearer abc.def`, `auth: [redacted]`},
		"url password":      {`dial postgres://u:p@db:5432/x`, `dial postgres://[redacted]@db:5432/x`},
		"agent token":       {`t=agt_` + b43 + `,`, `t=[redacted],`},
		"api token":         {`api_` + b43, `[redacted]`},
		"flow token":        {`flow_` + b52 + ` ok`, `[redacted] ok`},
		"identifiers":       {`api_key agt_web1 flow_session`, `api_key agt_web1 flow_session`},
		"token as URL user": {`https://api_` + b43 + `:hunter2@host/x`, `https://[redacted]@host/x`},
		"escaped line end":  {`msg="env:\napi_` + b43 + `\nghp_abcdef"`, `msg="env:\n[redacted]\n[redacted]"`},
		"colour codes":      {"\x1b[32mapi_" + b43 + "\x1b[0m \x1b[1;31mghp_abc\x1b[0m", "\x1b[32m[redacted]\x1b[0m \x1b[1;31m[redacted]\x1b[0m"},
		"break in password": {`postgres://u:a\nb@db/x`, `postgres://[redacted]@db/x`},
		"JSON colour code":  {`{"a":"\u001b[32mghp_abc"}`, `{"a":"\u001b[32m[redacted]"}`},
		"broken JSON":       {`{"a":"Bearer abc"`, `{"a":"[redacted]"`},
		"JSON value":        {`{"message":"Bearer abc","n":1}`, `{"message":"[redacted]","n":1}`},
		"JSON key":          {`{"api_` + b43 + `":1}`, `{"[redacted]":1}`},
		"JSON nested":       {`{"labels":{"a":["x","Bearer abc"]}}`, `{"labels":{"a":["x","[redacted]"]}}`},
		"JSON escaped":      {`{"a":"Bearer\tabc \"<q>\""}`, `{"a":"[redacted] \"<q>\""}`},
		"JSON without a secret": {`{ "b":1.0, "a":12345678901234567890, "a":"\u00e4\/" }`,
			`{ "b":1.0, "a":12345678901234567890, "a":"\u00e4\/" }`},
		"JSON keeps the rest": {`{"b":1.0,"a":"\u00e4","c":"Bearer x"}`, `{"b":1.0,"a":"\u00e4","c":"[redacted]"}`},
		"JSON fields stay apart": {`{"url":"postgres://db:5432/x","mail":"a@b"}`,
			`{"url":"postgres://db:5432/x","mail":"a@b"}`},

		"proxy access log": {
			`192.0.2.4 - - [27/Dec/2026:06:47:08 +0000] "GET /cal/feed.ics?apikey=9f3c51 HTTP/2.0" 200 393 "-" "-" 1 "x@docker" "http://192.0.2.8:8080" 1ms`,
			`192.0.2.4 - - [27/Dec/2026:06:47:08 +0000] "GET /cal/feed.ics?apikey=[redacted] HTTP/2.0" 200 393 "-" "-" 1 "x@docker" "http://192.0.2.8:8080" 1ms`},
		"sign-in callback": {`"GET /auth/callback?code=ab.c-1&state=x_y%3D HTTP/2.0" 302`,
			`"GET /auth/callback?code=[redacted]&state=[redacted] HTTP/2.0" 302`},
		"reset link": {`"GET /wp-login.php?action=rp&key=aB3xyz&login=jo HTTP/1.1"`,
			`"GET /wp-login.php?action=rp&key=[redacted]&login=jo HTTP/1.1"`},
		"referer": {`"GET /style.css HTTP/1.1" 200 5 "https://app.example.com/course?id=7&sesskey=aB3" "Mozilla/5.0"`,
			`"GET /style.css HTTP/1.1" 200 5 "https://app.example.com/course?id=7&sesskey=[redacted]" "Mozilla/5.0"`},
		"parameter spellings": {`/x?API-Key=a&apiKey=b&TOKEN=c&_wpnonce=d&X-Amz-Signature=e&page=2`,
			`/x?API-Key=[redacted]&apiKey=[redacted]&TOKEN=[redacted]&_wpnonce=[redacted]&X-Amz-Signature=[redacted]&page=2`},
		"parameter at the end":      {`GET /x?a=1&token=abc`, `GET /x?a=1&token=[redacted]`},
		"parameter before fragment": {`/x?token=abc#top`, `/x?token=[redacted]#top`},
		"parameter in markup":       {`<a href='/x?a=1&amp;token=abc&amp;b=2'>`, `<a href='/x?a=1&amp;token=[redacted]&amp;b=2'>`},
		"parameters apart by ;":     {`/x?a=1;token=abc;b=2 c`, `/x?a=1;token=[redacted];b=2 c`},
		"parameter encoded":         {`/x?password=a%26b%20c+d/?=&b=%20`, `/x?password=[redacted]&b=%20`},
		"parameter empty":           {`/x?token=&key= &sid="" ?code=`, `/x?token=&key= &sid="" ?code=`},
		"parameter in inner URL":    {`/x?next=/y?token=abc`, `/x?next=/y?token=[redacted]`},
		"parameter in form body":    {`body user=jo&password=abc`, `body user=jo&password=[redacted]`},
		"parameter before colour":   {"/x?token=abc\x1b[0m", "/x?token=[redacted]\x1b[0m"},
		"parameter in quoted text":  {`msg="GET \"/x?token=a\\b\" 200"`, `msg="GET \"/x?token=[redacted]\" 200"`},
		"parameter in quoted JSON":  {`out {"u":"/x?a=1\u0026token=abc\u0026b=2"}`, `out {"u":"/x?a=1\u0026token=[redacted]\u0026b=2"}`},
		"parameter in a password":   {`postgres://u:p?key=x@db/y`, `postgres://[redacted]@db/y`},
		"parameter with a token":    {`/x?token=ghp_abc.d&b=2`, `/x?token=[redacted]&b=2`},
		"JSON parameters": {`{"path":"/x?a=1&token=abc","n":1,"code":"x"}`,
			`{"path":"/x?a=1&token=[redacted]","n":1,"code":"x"}`},
		"JSON escaped &":     {`{"path":"/x?a=1\u0026token=abc\u0026b=2"}`, `{"path":"/x?a=1&token=[redacted]&b=2"}`},
		"JSON escaped slash": {`{"path":"\/x?token=abc\/d"}`, `{"path":"/x?token=[redacted]"}`},
		"JSON in JSON": {`{"m":"{\"u\":\"/x?a=1\\u0026key=abc\"}"}`,
			`{"m":"{\"u\":\"/x?a=1\\u0026key=[redacted]\"}"}`},
		"parameters masked before": {`/x?token=[redacted]&b=2`, `/x?token=[redacted]&b=2`},
		"harmless parameters": {`/x?page=2&monkey=1&keys=2&tokens=3&token_type=b&login=jo&barcode=4`,
			`/x?page=2&monkey=1&keys=2&tokens=3&token_type=b&login=jo&barcode=4`},
		"outside a URL": {`key=value token=abc; code=7;state=open`, `key=value token=abc; code=7;state=open`},
		"behind a URL":  {`/x?a=1 b;key=value "/y?a" ;code=7`, `/x?a=1 b;key=value "/y?a" ;code=7`},

		"form body in quoted JSON": {`out {"body":"user=jo\u0026password=abc"}`, `out {"body":"user=jo\u0026password=[redacted]"}`},

		"bare query":           {`{"url.query":"token=abc&page=2"}`, `{"url.query":"token=[redacted]&page=2"}`},
		"bare form body":       {`body password=abc&user=jo`, `body password=[redacted]&user=jo`},
		"bare query in logfmt": {`level=info query=token=abc&page=2 code=7`, `level=info query=token=[redacted]&page=2 code=7`},
		"bare query harmless":  {`page=2&start=3 key=value a&b code=7`, `page=2&start=3 key=value a&b code=7`},

		"' in a value":       {`user=jo&password=o'brien123`, `user=jo&password=[redacted]`},
		"' around a URL":     {`get '/x?token=abc', then 'token=abc&b=2'`, `get '/x?token=[redacted]', then 'token=[redacted]&b=2'`},
		"; in a value":       {`/x?password=ab;cd99`, `/x?password=[redacted]`},
		"; before parameter": {`/x?password=ab;page=9`, `/x?password=[redacted];page=9`},

		"password names": {`/x?new_password=a&confirmPassword=b&a-very-long-name-before-the-word-password=c&password_hint=d`,
			`/x?new_password=[redacted]&confirmPassword=[redacted]&a-very-long-name-before-the-word-password=[redacted]&password_hint=d`},
		"page tokens": {`/x?page_token=a&nextPageToken=b&continuation-token=c`, `/x?page_token=a&nextPageToken=b&continuation-token=c`},

		"brackets":          {`user[name]=jo&user[password]=abc&b=2`, `user[name]=jo&user[password]=[redacted]&b=2`},
		"brackets first":    {`user[password]=abc&user[name]=jo`, `user[password]=[redacted]&user[name]=jo`},
		"brackets encoded":  {`/x?user%5Breset_password_token%5D=abc&b=2`, `/x?user%5Breset_password_token%5D=[redacted]&b=2`},
		"brackets empty":    {`/x?token[]=abc&b[]=2`, `/x?token[]=[redacted]&b[]=2`},
		"brackets harmless": {`/x?token[page]=2&key[0]=3 [key]=4`, `/x?token[page]=2&key[0]=3 [key]=4`},

		"encoded URL": {`/login?next=%2Finvite%3Ftoken%3Dabc123`, `/login?next=%2Finvite%3Ftoken%3D[redacted]`},
		"encoded URL goes on": {`/login?next=%2Fcb%3fcode%3dabc%26page%3d2%26state%3Dx%23top&b=2`,
			`/login?next=%2Fcb%3fcode%3d[redacted]%26page%3d2%26state%3D[redacted]%23top&b=2`},
		"encoded URL harmless": {`/login?next=%2Fx%3Fpage%3D2%26q%3D50%25&b=2`, `/login?next=%2Fx%3Fpage%3D2%26q%3D50%25&b=2`},

		"fragment": {`/cb#access_token=abc&token_type=bearer`, `/cb#access_token=[redacted]&token_type=bearer`},
		"fragment harmless": {`/docs#section-2 issue #12 key=value`,
			`/docs#section-2 issue #12 key=value`},
		"markup &": {`/x?a=1&#038;token=abc&#38;sid=d&#038;b=2`, `/x?a=1&#038;token=[redacted]&#38;sid=[redacted]&#038;b=2`},

		"path parameter": {`GET /index;jsessionid=ABC123?x=1 HTTP/1.1`, `GET /index;jsessionid=[redacted]?x=1 HTTP/1.1`},
		"path parameter harmless": {`GET /index;v=1;key=2?x=1 HTTP/1.1`,
			`GET /index;v=1;key=2?x=1 HTTP/1.1`},

		"escaped =":          {`out "/x?token\u003dabc\u0026b\u003D2 /y?sid\u003Dabc"`, `out "/x?token\u003d[redacted]\u0026b\u003D2 /y?sid\u003D[redacted]"`},
		"escaped = harmless": {`out "/x?page\u003d2 token\u003dabc"`, `out "/x?page\u003d2 token\u003dabc"`},

		"escaped line ends": {`msg="/x?token=abc\nnext /x?sid=a\r\nkey=b /x?sid=c\tend"`,
			`msg="/x?token=[redacted]\nnext /x?sid=[redacted]\r\nkey=b /x?sid=[redacted]\tend"`},

		"numbered passwords": {`/x?password_confirmation=a&password1=b&password2=c&passwordConfirm=d&password_repeat=e&pass1=f&pass2=g`,
			`/x?password_confirmation=[redacted]&password1=[redacted]&password2=[redacted]&passwordConfirm=[redacted]&password_repeat=[redacted]&pass1=[redacted]&pass2=[redacted]`},
		"numbered harmless": {`/x?password_hint=a&page1=b&confirm=c&repeat=2&pass_count=3`, `/x?password_hint=a&page1=b&confirm=c&repeat=2&pass_count=3`},
		"secret names": {`/x?app_secret=a&secretAccessKey=b&subscription-key=c&remember_token=d&passcode=e&maps_api_key=f&secret=g`,
			`/x?app_secret=[redacted]&secretAccessKey=[redacted]&subscription-key=[redacted]&remember_token=[redacted]&passcode=[redacted]&maps_api_key=[redacted]&secret=[redacted]`},
		"secret names harmless": {`/x?secretary=a&secret_id=b&apikey_name=c`, `/x?secretary=a&secret_id=b&apikey_name=c`},

		"name segments": {`/x?user.password=a&form:password=b&hub.verify_token=c&auth.token=d&ctl00%24password=e`,
			`/x?user.password=[redacted]&form:password=[redacted]&hub.verify_token=[redacted]&auth.token=[redacted]&ctl00%24password=[redacted]`},
		"name segments harmless": {`/x?token.page=1&hub.mode=a&key:name=b c.key=d`, `/x?token.page=1&hub.mode=a&key:name=b c.key=d`},
		"name encoded":           {`/x?api%5Fkey=a&api%2dkey=b&page%5Fkeys=c`, `/x?api%5Fkey=[redacted]&api%2dkey=[redacted]&page%5Fkeys=c`},

		"JSON whole string": {`{"url.query":"token=abc","n":1}`, `{"url.query":"token=[redacted]","n":1}`},
		"JSON not a whole string": {`{"m":"token=abc ok","a":"level=info key=1","b":"page=2","c":"say \"key=1\"","token=":"x"}`,
			`{"m":"token=abc ok","a":"level=info key=1","b":"page=2","c":"say \"key=1\"","token=":"x"}`},
		"logfmt":               {`level=info token=abc`, `level=info token=abc`},
		"logfmt quoted":        {`"token=abc"`, `"token=abc"`},
		"whole line":           {`token=abc`, `token=abc`},
		"broken JSON line":     {`{"q":"token=abc"`, `{"q":"token=abc"`},
		"backtick in a value":  {"user=jo&password=a`b1", "user=jo&password=[redacted]"},
		"backticks around URL": {"see `/x?token=abc`, `/y?page=2`", "see `/x?token=[redacted]`, `/y?page=2`"},

		"JSON backslash in a value": {`{"path":"/x?password=ab\\ncd12&b=2"}`, `{"path":"/x?password=[redacted]&b=2"}`},
		"JSON line end after value": {`{"m":"/x?password=ab\ncd12 b=2"}`, `{"m":"/x?password=[redacted]\ncd12 b=2"}`},

		"twice encoded URL": {`/a?u=%252Fx%253Ftoken%253Dabc%2526b%253D2%26c%3D3`,
			`/a?u=%252Fx%253Ftoken%253D[redacted]%2526b%253D2%26c%3D3`},
		"twice encoded URL's end": {`/a?u=%253Ftoken%253Dabc%26c%3D3&d=4`, `/a?u=%253Ftoken%253D[redacted]%26c%3D3&d=4`},
		"once encoded holds &":    {`/a?u=%3Ftoken%3Dab%2526c%26d`, `/a?u=%3Ftoken%3D[redacted]%26d`},
		"twice encoded harmless":  {`/a?u=%253Fpage%253D2%2526q%253D50%2525`, `/a?u=%253Fpage%253D2%2526q%253D50%2525`},

		"encoded path parameter":          {`/a?u=%2Fx%3Bjsessionid%3Dabc%3Fpage%3D1&b=2`, `/a?u=%2Fx%3Bjsessionid%3D[redacted]%3Fpage%3D1&b=2`},
		"encoded path parameter harmless": {`/a?u=%2Fx%3Bv%3D1`, `/a?u=%2Fx%3Bv%3D1`},

		"JSON escaped line end":  {`{"m":"\\npassword=abc&user=jo"}`, `{"m":"\\npassword=[redacted]&user=jo"}`},
		"JSON control character": {`{"m":"\bpassword=abc&user=jo"}`, `{"m":"\bpassword=[redacted]&user=jo"}`},
	}
}

// Each name at the start of a word looks ahead for an &; what that costs must not grow with the text behind it.
func TestParamScanner_isLinear(t *testing.T) {
	for _, piece := range []string{"key=", "key%3D", "key=key%3D", "key='", "key=;", ";jsessionid=", "?key=;", "?key%3D", "x? key=a ", "key%253D",
		"key=%25", "?key=`"} {
		s := strings.Repeat(piece, 5000) + "?"
		p := newParamScanner(s, plainText)
		for ok := true; ok; {
			_, _, ok = p.next()
		}
		if p.steps == 0 {
			t.Errorf("%q: nothing was measured", piece)
		}
		if limit := 4 * len(s); p.steps > limit {
			t.Errorf("%q: %d steps for %d bytes, want at most %d", piece, p.steps, len(s), limit)
		}
	}
}

func TestSecretParams(t *testing.T) {
	for name := range secretParams {
		if in, want := "/x?"+name+"=abc", "/x?"+name+"=[redacted]"; redacted(in) != want {
			t.Errorf("redact(%s) = %s, want %s", in, redacted(in), want)
		}
	}
}

// redacted is redact's text alone.
func redacted(text string) string {
	masked, _ := redact(text)
	return masked
}

func TestRedact(t *testing.T) {
	for name, tc := range redactCases() {
		got, changed := redact(tc.in)
		if got != tc.want {
			t.Errorf("%s: redact(%s) =\n%s, want\n%s", name, tc.in, got, tc.want)
		}
		if changed != (tc.in != tc.want) {
			t.Errorf("%s: redact(%s) reports changed = %t", name, tc.in, changed)
		}
	}
}

func TestRedact_changed(t *testing.T) {
	for name, tc := range map[string]struct {
		in            string
		mayMask, want bool
	}{
		"masked":                {`auth: Bearer abc`, true, true},
		"clean":                 {`GET /x 200`, false, false},
		"trigger, no secret":    {`api_key`, true, false},
		"trigger in JSON":       {`{"url":"postgres://db:5432/x","a":"\u00e4\/"}`, true, false},
		"masked by the app":     {`/x?token=[redacted]&b=2`, true, false},
		"mask as long as value": {`/x?token=0123456789`, true, true},
	} {
		if got := mayMask(tc.in); got != tc.mayMask {
			t.Errorf("%s: mayMask(%s) = %t, want %t", name, tc.in, got, tc.mayMask)
		}
		if got, changed := redact(tc.in); changed != tc.want {
			t.Errorf("%s: redact(%s) = %s, %t, want %t", name, tc.in, got, changed, tc.want)
		}
	}
}

// fullLine is a line of exactly agentwire.MaxLineBytes whose mask is longer than its secret, and what becomes of it.
func fullLine() redactCase {
	const head, tail = `{"message":"postgres://u:p@db `, `"}`
	fill := strings.Repeat("x", agentwire.MaxLineBytes-len(head)-len(tail))
	return redactCase{head + fill + tail, `{"message":"postgres://*@db ` + fill + tail}
}

// The hub stores an ECS line over MaxLineBytes raw: a mask longer than its secret must not push one over.
func TestRedact_keepsTheLineLimit(t *testing.T) {
	tc := fullLine()
	if got := redacted(tc.in); got != tc.want {
		t.Errorf("redact = %.40s… %d bytes, want %.40s… %d bytes", got, len(got), tc.want, len(tc.want))
	}
}

// secretLines is every shape of secret in every place that could hide it from mayMask.
func secretLines() []string {
	var lines []string
	for _, s := range []struct{ before, trigger, after string }{
		{"postgres", "://", "user:pw@db:5432/x"}, {"https", "://", "user:pw@host/x"}, {"redis", "://", ":pw@host"},
		{"MONGODB+srv", "://", "user:pw@host"},
		{"", "Bearer", " x"}, {"", "bEaReR", " x"},
		{"", "gh" + "p_", "aB3"}, {"", "gh" + "o_", "aB3"}, {"", "gh" + "u_", "aB3"}, {"", "gh" + "s_", "aB3"},
		{"", "gh" + "r_", "aB3"}, {"", "github" + "_pat_", "aB3"},
		{"", "sk" + "-", strings.Repeat("a", 20)}, {"", "ey" + "J", "hbn0.eyJzdWIi.c2ln-_"},
		{"", "agt_", b43}, {"", "api_", b43}, {"", "flow_", b52},
		{"/x", "?token=", "abc"}, {"/x?a=1", "&Api-Key=", "abc"}, {"/x?a=1", ";sid=", "abc"},
		{"", "token=", "abc&page=2"}, {"", "user[password]=", "a'b;c&d=2"}, {"/x?next=%2Fy", "%3Ftoken%3D", "abc%26b"},
		{"/x?next=%252Fy", "%253Ftoken%253D", "abc%2526b"}, {"/x?next=%2Fy", "%3Bjsessionid%3D", "abc%3Fa"},
		{"/x?a=1", "&hub.verify%5Ftoken=", "a`b"},
		{"/x", "#token=", "abc"}, {"/x?a=1", "&#038;token=", "abc"}, {"/x", ";jsessionid=", "abc?a=1"},
	} {
		v := s.before + s.trigger + s.after
		lines = append(lines, v, " \t "+v, "\x1b[31m"+v+"\x1b[0m", `\n`+v+`\t`, `\t`+v+`\n`, `{"message":"`+v+`"}`,
			" \t{\"message\":\""+v+"\",\"n\":1}", `{"message":"one\n`+v+`\ttwo"}`, `{"`+v+`":1}`)
		inJSON := func(escaped string) {
			lines = append(lines, `{"message":"`+escaped+`"}`, " \t{\"message\":\"start "+escaped+"\"}")
		}
		for i, c := range []byte(s.trigger) {
			before, after := s.before+s.trigger[:i], s.trigger[i+1:]+s.after
			inJSON(before + fmt.Sprintf(`\u%04x`, c) + after)
			inJSON(before + fmt.Sprintf(`\u%04X`, c) + after)
			if c == '/' {
				inJSON(before + `\/` + after)
			}
		}
		if strings.Contains(v, "/") {
			inJSON(strings.ReplaceAll(v, "/", `\/`))
		}
	}
	return lines
}

func TestRedact_shortcutFindsEverySecret(t *testing.T) {
	for _, in := range secretLines() {
		got, want := redacted(in), redactSlow(in)
		if got != want {
			t.Errorf("redact(%q) =\n%q, without the shortcut\n%q", in, got, want)
		}
		if !strings.Contains(want, logging.Redacted) {
			t.Errorf("%q holds no secret: %q", in, want)
		}
	}
	for name, tc := range redactCases() {
		if got, want := redacted(tc.in), redactSlow(tc.in); got != want {
			t.Errorf("%s: redact(%q) =\n%q, without the shortcut\n%q", name, tc.in, got, want)
		}
	}
	if in := fullLine().in; redacted(in) != redactSlow(in) {
		t.Error("a full line differs without the shortcut")
	}
}

func FuzzRedact(f *testing.F) {
	for _, s := range secretLines() {
		f.Add(s)
	}
	for _, tc := range redactCases() {
		f.Add(tc.in)
	}
	f.Add(fullLine().in)
	f.Fuzz(func(t *testing.T, s string) {
		if len(s) > agentwire.MaxLineBytes {
			t.Skip("no line is longer")
		}
		if got, want := redacted(s), redactSlow(s); got != want {
			t.Errorf("redact(%q) =\n%q, without the shortcut\n%q", s, got, want)
		}
	})
}

func TestRedact_cleanLineAllocatesNothing(t *testing.T) {
	line := benchECS(4711, "request served from the session cache")
	if n := testing.AllocsPerRun(100, func() { redact(line) }); n != 0 {
		t.Errorf("%v allocations, want 0", n)
	}
}

// Masking changes a line's text only, never its position: a resume would send or drop the wrong lines.
func TestLogs_redacts(t *testing.T) {
	r := logOf(t, false, []msg{{at(1), frameStdout, "Bearer abc\n"}, {at(1), frameStdout, "b\n"},
		{at(2), frameStderr, `{"message":"Bearer abc"}` + "\n"}})
	want := []agentwire.Line{
		line(1, 0, agentwire.StreamStdout, "[redacted]"), line(1, 1, agentwire.StreamStdout, "b"),
		line(2, 0, agentwire.StreamStderr, `{"message":"[redacted]"}`)}
	want[0].Masked, want[2].Masked = true, true
	wantLines(t, "all", mustRead(t, r, LogOptions{}), want)
}
