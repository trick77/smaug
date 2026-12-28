package journal

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/trick77/smaug/internal/agentwire"
)

// at is the time of the n-th entry.
func at(n int) time.Time { return time.Date(2026, 12, 23, 4, 26, 40, n*1000, time.UTC) }

// doc is the n-th entry as journalctl writes it, with these fields.
func doc(n int, fields string) string {
	return fmt.Sprintf(`{"__REALTIME_TIMESTAMP":"%d","__SEQNUM":"%d","_BOOT_ID":"x",%s}`, at(n).UnixMicro(), n, fields)
}

// convert is what becomes of the first entry with these fields.
func convert(t *testing.T, fields string) (Source, []agentwire.Line) {
	t.Helper()
	e, ok := parse([]byte(doc(1, fields)))
	if !ok {
		t.Fatalf("not an entry: %s", fields)
	}
	return e.lines()
}

func quoted(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestLevel(t *testing.T) {
	for name, tc := range map[string]struct{ priority, message, want string }{
		"emerg":                {"0", "x", "error"},
		"alert":                {"1", "x", "error"},
		"crit":                 {"2", "x", "error"},
		"err":                  {"3", "x", "error"},
		"warning":              {"4", "x", "warn"},
		"notice":               {"5", "x", ""},
		"info":                 {"6", "x", ""},
		"debug":                {"7", "x", ""},
		"other":                {"8", "x", ""},
		"logfmt over info":     {"6", `time="2026-12-23T04:26:41Z" level=error msg="x"`, "error"},
		"logfmt over err":      {"3", `time="2026-12-23T04:26:41Z" level=info msg="x"`, ""},
		"word over notice":     {"5", "WARN x", "warn"},
		"ecs over info":        {"6", `{"log.level":"error","message":"x"}`, "error"},
		"ecs over err":         {"3", `{"log.level":"info","message":"x"}`, ""},
		"json without a level": {"4", `{"message":"ERROR x"}`, "warn"},
		"level in a quote":     {"6", `x "ERROR y"`, ""},
	} {
		_, lines := convert(t, `"PRIORITY":`+quoted(tc.priority)+`,"MESSAGE":`+quoted(tc.message))
		got := ""
		if len(lines) > 0 {
			got = lines[0].Level
		}
		if got != tc.want || len(lines) > 1 {
			t.Errorf("%s: %d lines of level %q, want %q", name, len(lines), got, tc.want)
		}
	}
	if _, lines := convert(t, `"MESSAGE":"x"`); lines != nil {
		t.Errorf("no priority: %+v, want nothing", lines)
	}
}

func TestSource(t *testing.T) {
	long := strings.Repeat("u", 2*agentwire.MaxField)
	for name, tc := range map[string]struct{ fields, want string }{
		"kernel":              {`"_TRANSPORT":"kernel","SYSLOG_IDENTIFIER":"kernel","_SYSTEMD_UNIT":"a.service"`, "kernel"},
		"unit":                {`"_SYSTEMD_UNIT":"docker.service","SYSLOG_IDENTIFIER":"dockerd"`, "docker.service"},
		"instance":            {`"_SYSTEMD_UNIT":"systemd-coredump@3-12-0.service"`, "systemd-coredump@.service"},
		"instance with a dot": {`"_SYSTEMD_UNIT":"openvpn@a.b.service"`, "openvpn@.service"},
		"at without a type":   {`"_SYSTEMD_UNIT":"a.b@c"`, "a.b@c"},
		"scope":               {`"_SYSTEMD_UNIT":"session-3.scope","SYSLOG_IDENTIFIER":"sshd","_COMM":"x"`, "sshd"},
		"comm":                {`"_COMM":"cron"`, "cron"},
		"unfit identifier":    {`"SYSLOG_IDENTIFIER":"my job 17","_COMM":"job_a-b.c@d"`, "job_a-b.c@d"},
		"long identifier":     {`"SYSLOG_IDENTIFIER":"` + strings.Repeat("i", 65) + `"`, "journal"},
		"line end":            {`"SYSLOG_IDENTIFIER":"a\n"`, "journal"},
		"nothing":             {`"_SYSTEMD_UNIT":null`, "journal"},
		"field twice":         {`"SYSLOG_IDENTIFIER":["a","b"]`, "a"},
		"long unit":           {`"_SYSTEMD_UNIT":"` + long + `"`, long[:agentwire.MaxField-len("journal:")]},
	} {
		src, _ := convert(t, `"PRIORITY":"3","MESSAGE":"x",`+tc.fields)
		if src != (Source{ID: "journal:" + tc.want, Name: tc.want}) || len(src.ID) > agentwire.MaxField {
			t.Errorf("%s: %+v, want %s", name, src, tc.want)
		}
	}
}

func TestText(t *testing.T) {
	const command = "user : PWD=/root ; COMMAND=/usr/bin/mysql -psecret COMMAND=x"
	for name, tc := range map[string]struct{ fields, message, want string }{
		"clean":            {`"_COMM":"x"`, "COMMAND=ls proctitle=ls", "COMMAND=ls proctitle=ls"},
		"secret":           {`"_COMM":"x"`, "dial postgres://user:pw@host/db", "dial postgres://[redacted]@host/db"},
		"sudo":             {`"SYSLOG_IDENTIFIER":"sudo"`, command, "user : PWD=/root ; COMMAND=<masked>"},
		"sudo in a unit":   {`"_SYSTEMD_UNIT":"backup.service","_COMM":"sudo"`, command, "user : PWD=/root ; COMMAND=<masked>"},
		"sudo, no command": {`"_COMM":"sudo"`, "pam failed", "pam failed"},
		"audit hex":        {`"_TRANSPORT":"audit"`, "PROCTITLE proctitle=2F62696E a=1", "PROCTITLE proctitle=<masked> a=1"},
		"audit quoted":     {`"_TRANSPORT":"audit"`, `proctitle="ls -psecret" a=1`, "proctitle=<masked> a=1"},
		"audit cut off":    {`"_TRANSPORT":"audit"`, `proctitle="ls -psec`, "proctitle=<masked>"},
		"audit last":       {`"_TRANSPORT":"audit"`, `a proctitle=6C73`, "a proctitle=<masked>"},
	} {
		_, lines := convert(t, `"PRIORITY":"3","MESSAGE":`+quoted(tc.message)+","+tc.fields)
		if len(lines) != 1 || lines[0].Text != tc.want || lines[0].Masked != (tc.want != tc.message) {
			t.Errorf("%s: %+v, want %q", name, lines, tc.want)
		}
	}
}

func TestMessage_forms(t *testing.T) {
	for name, tc := range map[string]struct{ message, want string }{
		"bytes":        {`[98,97,100,255,32,254,33]`, "bad !"},
		"spaced bytes": {`[ 98, 97 ]`, "ba"},
		"twice":        {`["one","two"]`, "one"},
		"bytes twice":  {`[[104,105],"two"]`, "hi"},
	} {
		_, lines := convert(t, `"PRIORITY":"3","MESSAGE":`+tc.message)
		if len(lines) != 1 || lines[0].Text != tc.want || lines[0].Masked {
			t.Errorf("%s: %+v, want %q", name, lines, tc.want)
		}
	}
}

func TestLines_pieces(t *testing.T) {
	const limit = agentwire.MaxLineBytes
	for name, tc := range map[string]struct {
		text string
		want []int // sizes
	}{
		"one line":       {strings.Repeat("x", limit), []int{limit}},
		"one byte more":  {strings.Repeat("x", limit+1), []int{limit, 1}},
		"rune at a cut":  {strings.Repeat("x", limit-1) + "€y", []int{limit - 1, 4}},
		"rest is lost":   {strings.Repeat("x", 9*limit), []int{limit, limit, limit, limit, limit, limit, limit, limit}},
		"level of piece": {"ERROR " + strings.Repeat("x", limit), []int{limit, 6}},
	} {
		src, lines := convert(t, `"PRIORITY":"4","MESSAGE":`+quoted(tc.text))
		if len(lines) != len(tc.want) || src.Name != "journal" {
			t.Errorf("%s: %d lines of %+v, want %d", name, len(lines), src, len(tc.want))
			continue
		}
		joined := ""
		for i, l := range lines {
			if len(l.Text) != tc.want[i] || !utf8.ValidString(l.Text) || l.N != 8+i || !l.TS.Equal(at(1)) ||
				l.Level != lines[0].Level {
				t.Errorf("%s: piece %d: %d bytes, N %d, %s, %s", name, i, len(l.Text), l.N, l.TS, l.Level)
			}
			joined += l.Text
		}
		if !strings.HasPrefix(tc.text, joined) {
			t.Errorf("%s: the pieces are not the text", name)
		}
	}
}

func TestParse_refuses(t *testing.T) {
	entry := func(ts, seq, message string) string {
		return `{"__REALTIME_TIMESTAMP":` + ts + `,"__SEQNUM":` + seq + `,"MESSAGE":` + message + `}`
	}
	if _, ok := parse([]byte(entry(`"1"`, `"1"`, `"x"`))); !ok {
		t.Fatal("a sound entry was refused")
	}
	for name, in := range map[string]string{
		"nothing":        "",
		"no json":        "-- No entries --",
		"cut off":        `{"MESSAGE":"x`,
		"null":           "null",
		"no message":     entry(`"1"`, `"1"`, `null`),
		"empty message":  entry(`"1"`, `"1"`, `""`),
		"no bytes":       entry(`"1"`, `"1"`, `[]`),
		"not a byte":     entry(`"1"`, `"1"`, `[256]`),
		"message object": entry(`"1"`, `"1"`, `{}`),
		"no time":        entry(`null`, `"1"`, `"x"`),
		"time zero":      entry(`"0"`, `"1"`, `"x"`),
		"time too large": entry(`"`+strconv.FormatInt(maxMicros+1, 10)+`"`, `"1"`, `"x"`),
		"no seqnum":      entry(`"1"`, `null`, `"x"`),
		"huge seqnum":    entry(`"1"`, `"`+strconv.Itoa(maxSeq+1)+`"`, `"x"`),
	} {
		if e, ok := parse([]byte(in)); ok {
			t.Errorf("%s: %+v", name, e)
		}
	}
}
