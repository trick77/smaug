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
	}
}

func TestRedact(t *testing.T) {
	for name, tc := range redactCases() {
		if got := redact(tc.in); got != tc.want {
			t.Errorf("%s: redact(%s) =\n%s, want\n%s", name, tc.in, got, tc.want)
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
	if got := redact(tc.in); got != tc.want {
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
		got, want := redact(in), redactSlow(in)
		if got != want {
			t.Errorf("redact(%q) =\n%q, without the shortcut\n%q", in, got, want)
		}
		if !strings.Contains(want, logging.Redacted) {
			t.Errorf("%q holds no secret: %q", in, want)
		}
	}
	for name, tc := range redactCases() {
		if got, want := redact(tc.in), redactSlow(tc.in); got != want {
			t.Errorf("%s: redact(%q) =\n%q, without the shortcut\n%q", name, tc.in, got, want)
		}
	}
	if in := fullLine().in; redact(in) != redactSlow(in) {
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
		if got, want := redact(s), redactSlow(s); got != want {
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
	wantLines(t, "all", mustRead(t, r, LogOptions{}), []agentwire.Line{
		line(1, 0, agentwire.StreamStdout, "[redacted]"), line(1, 1, agentwire.StreamStdout, "b"),
		line(2, 0, agentwire.StreamStderr, `{"message":"[redacted]"}`)})
}
