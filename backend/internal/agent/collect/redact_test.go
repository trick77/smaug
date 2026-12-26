package collect

import (
	"strings"
	"testing"

	"github.com/trick77/smaug/internal/agentwire"
)

func TestRedact(t *testing.T) {
	var (
		b43 = strings.Repeat("aB3-_", 8) + "xyA"
		b52 = strings.Repeat("ab27", 13)
	)
	for name, tc := range map[string]struct{ in, want string }{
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
	} {
		if got := redact(tc.in); got != tc.want {
			t.Errorf("%s: redact(%s) =\n%s, want\n%s", name, tc.in, got, tc.want)
		}
	}
}

// The hub stores an ECS line over MaxLineBytes raw: a mask longer than its secret must not push one over.
func TestRedact_keepsTheLineLimit(t *testing.T) {
	const head, tail = `{"message":"postgres://u:p@db `, `"}`
	fill := strings.Repeat("x", agentwire.MaxLineBytes-len(head)-len(tail))
	if got, want := redact(head+fill+tail), `{"message":"postgres://*@db `+fill+tail; got != want {
		t.Errorf("redact = %.40s… %d bytes, want %.40s… %d bytes", got, len(got), want, len(want))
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
