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
		"client's word, info":  {"6", "Invalid user ERROR from 203.0.113.9 port 4022", ""},
		"client's word, err": {"3", "error: maximum authentication attempts exceeded for invalid user DEBUG from 1.2.3.4",
			"error"},
		"plain json level":                        {"6", `{"level":"error","ts":1798000000.1,"logger":"tls.obtain","msg":"could not get certificate"}`, "error"},
		"first word raises":                       {"6", "ERROR: disk full", "error"},
		"first word is no less than the priority": {"3", "INFO: all good", "error"},
		"brackets over info":                      {"6", "[ERROR] x", "error"},
		"client's logfmt, err": {"3", "error: maximum authentication attempts exceeded for invalid user level=debug from 1.2.3.4",
			"error"},
		"client's brackets, err": {"3", "error: maximum authentication attempts exceeded for invalid user [DEBUG] from 1.2.3.4",
			"error"},
		"client's logfmt, info":        {"6", "Invalid user level=error from 1.2.3.4", ""},
		"client's brackets, info":      {"6", "Invalid user [ERROR] from 1.2.3.4", ""},
		"dockerd":                      {"6", `time="2026-12-28T10:00:01Z" level=error msg=x`, "error"},
		"brackets behind a time":       {"6", "2026-12-28 10:00:01 [ERROR] x", "error"},
		"logfmt, level first":          {"6", "level=warn msg=x", "warn"},
		"word behind a time raises":    {"6", "2026-12-28 10:00:01 ERROR x", "error"},
		"word behind a time, no less":  {"3", "2026-12-28 10:00:01 INFO x", "error"},
		"json, masked in the middle":   {"6", `{"level":"error","msg":"hook failed: COMMAND=/usr/bin/x"}`, "error"},
		"syslog's name in ecs":         {"6", `{"@timestamp":"2026-12-28T10:00:00Z","log.level":"alert","message":"db gone"}`, "error"},
		"syslog's lower name over err": {"3", `{"log.level":"notice","message":"x"}`, ""},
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
	const hung = `"_TRANSPORT":"kernel","MESSAGE":"INFO: task jbd2/sda1-8:312 blocked for more than 120 seconds."`
	if _, lines := convert(t, `"PRIORITY":"3",`+hung); len(lines) != 1 || lines[0].Level != "error" {
		t.Errorf("the kernel's hung task: %+v, want an error", lines)
	}
	if _, lines := convert(t, `"PRIORITY":"6","_TRANSPORT":"kernel","MESSAGE":"[ERROR] x"`); lines != nil {
		t.Errorf("the kernel's text counts: %+v", lines)
	}
}

func TestLines_container(t *testing.T) {
	for _, name := range []string{"CONTAINER_ID", "CONTAINER_ID_FULL"} {
		if _, lines := convert(t, `"PRIORITY":"3","MESSAGE":"x","`+name+`":"0123456789ab"`); lines != nil {
			t.Errorf("%s: %+v, want nothing", name, lines)
		}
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
		"systemd-run":         {`"_SYSTEMD_UNIT":"run-u1234.service","SYSLOG_IDENTIFIER":"backup"`, "backup"},
		"systemd-run, random": {`"_SYSTEMD_UNIT":"run-r0f3a9c.service","_COMM":"backup"`, "backup"},
		"systemd-run, by pid": {`"_SYSTEMD_UNIT":"run-p812-i4711.service","_COMM":"backup"`, "backup"},
		"health check": {`"_SYSTEMD_UNIT":"` + strings.Repeat("0a", 32) + `-5d1e.service","SYSLOG_IDENTIFIER":"podman"`,
			"podman"},
		"like systemd-run's": {`"_SYSTEMD_UNIT":"run-upgrade.service"`, "run-upgrade.service"},
		"comm":               {`"_COMM":"cron"`, "cron"},
		"unfit identifier":   {`"SYSLOG_IDENTIFIER":"my job 17","_COMM":"job_a-b.c@d"`, "job_a-b.c@d"},
		"long identifier":    {`"SYSLOG_IDENTIFIER":"` + strings.Repeat("i", 65) + `"`, "journal"},
		"line end":           {`"SYSLOG_IDENTIFIER":"a\n"`, "journal"},
		"nothing":            {`"_SYSTEMD_UNIT":null`, "journal"},
		"field twice":        {`"SYSLOG_IDENTIFIER":["a","b"]`, "a"},
		"long unit":          {`"_SYSTEMD_UNIT":"` + long + `"`, long[:agentwire.MaxField-len("journal:")]},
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
		"clean": {`"_COMM":"x"`, "a ENV=b proctitle=ls (command continued) c", "a ENV=b proctitle=ls (command continued) c"},
		"sudo env": {`"SYSLOG_IDENTIFIER":"sudo"`, "user : 3 incorrect password attempts ; TTY=pts/0 ; PWD=/root ; USER=root ; " +
			"ENV=PGPASSWORD=hunter2 ; COMMAND=/usr/bin/psql",
			"user : 3 incorrect password attempts ; TTY=pts/0 ; PWD=/root ; USER=root ; ENV=<masked> ; COMMAND=<masked>"},
		"sudo env, cut off": {`"_COMM":"sudo"`, "user : USER=root ; ENV=A=1 PGPASSWORD=hunter2", "user : USER=root ; ENV=<masked>"},
		"sudo continued": {`"SYSLOG_IDENTIFIER":"sudo"`, "user : (command continued) --password hunter2",
			"user : (command continued) <masked>"},
		"pkexec": {`"PRIORITY":"2","_COMM":"pkexec"`, "user: Error executing command as another user: Not authorized " +
			"[USER=root] [TTY=unknown] [CWD=/] [COMMAND=/usr/bin/mysql -psecret]", "user: Error executing command as another " +
			"user: Not authorized [USER=root] [TTY=unknown] [CWD=/] [COMMAND=<masked>"},
		"secret":           {`"_COMM":"x"`, "dial postgres://user:pw@host/db", "dial postgres://[redacted]@host/db"},
		"sudo":             {`"SYSLOG_IDENTIFIER":"sudo"`, command, "user : PWD=/root ; COMMAND=<masked>"},
		"sudo in a unit":   {`"_SYSTEMD_UNIT":"backup.service","_COMM":"sudo"`, command, "user : PWD=/root ; COMMAND=<masked>"},
		"sudo, no command": {`"_COMM":"sudo"`, "pam failed", "pam failed"},
		"audit hex":        {`"_TRANSPORT":"audit"`, "PROCTITLE proctitle=2F62696E a=1", "PROCTITLE proctitle=<masked> a=1"},
		"audit quoted":     {`"_TRANSPORT":"audit"`, `proctitle="ls -psecret" a=1`, "proctitle=<masked> a=1"},
		"audit cut off":    {`"_TRANSPORT":"audit"`, `proctitle="ls -psec`, "proctitle=<masked>"},
		"audit last":       {`"_TRANSPORT":"audit"`, `a proctitle=6C73`, "a proctitle=<masked>"},
		"json": {`"_COMM":"x"`, `{"level":"error","msg":"hook failed: COMMAND=/usr/bin/x"}`,
			`{"level":"error","msg":"hook failed: COMMAND=<masked>`},
		"not the word COMMAND": {`"_COMM":"x"`, "SUBCOMMAND=a DB_COMMAND=b 2COMMAND=c", "SUBCOMMAND=a DB_COMMAND=b 2COMMAND=c"},
		"the word behind one":  {`"_COMM":"x"`, "SUBCOMMAND=a COMMAND=b\nc", "SUBCOMMAND=a COMMAND=<masked>"},
		"systemd-run": {`"SYSLOG_IDENTIFIER":"systemd"`, "Failed to start run-u123.service - /usr/bin/mysql -psecret.",
			"Failed to start run-u123.service - <masked>"},
		"systemd-run, by program": {`"_COMM":"systemd"`, "Failed to start run-p812-i4711.service - mysql -psecret.",
			"Failed to start run-p812-i4711.service - <masked>"},
		"systemd-run, scope": {`"_COMM":"systemd"`, "Failed to start run-r0f3a9c.scope - mysql -psecret.",
			"Failed to start run-r0f3a9c.scope - <masked>"},
		"systemd, a unit of its own": {`"_COMM":"systemd"`, "Failed to start run-upgrade.service - Upgrade all.",
			"Failed to start run-upgrade.service - Upgrade all."},
		"systemd-run, no description": {`"_COMM":"systemd"`, "run-u1.service: Failed with result 'exit-code'.",
			"run-u1.service: Failed with result 'exit-code'."},
		"like systemd's": {`"_COMM":"x"`, "run-u1.service - a", "run-u1.service - a"},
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
