package linelevel

import (
	"strings"
	"testing"
)

func TestRaw(t *testing.T) {
	const esc = "\x1b["
	for _, tt := range []struct{ name, text, want string }{
		{"logfmt", `time=2026-01-02T03:04:05.708Z level=WARN msg="call failed" kind=embed error="status 401"`, "warn"},
		{"logfmt, quoted time", `time="2026-01-02T03:04:05+01:00" level=error msg="Unsuccessful 1FA attempt" method=POST`, "error"},
		{"logfmt, quoted time, no level", `time="2026-01-02T03:04:05+01:00" msg="x" level=error`, ""},
		{"logfmt, unclosed time", `time="2026 level=error`, ""},
		{"logfmt, quoted value", `ts=1 level="warn" msg=x`, "warn"},
		{"logfmt, short name", `t=2026-01-02 lvl=dbug lvl=eror ERROR`, "error"},
		{"logfmt, lvl", "lvl=info", "info"},
		{"logfmt, level first", `level=warning ts=2026 msg="ERROR"`, "warn"},
		{"logfmt, a number", "level=30 msg=x", ""},
		{"logfmt, a longer value", "level=error-ish", ""},
		{"logfmt, no value", "level=", ""},
		{"Postgres error", `2026-01-02 03:04:05.552 UTC [621269] ERROR:  cannot drop portal "" while it is being set up`, "error"},
		{"Postgres log", "2026-01-02 03:04:05.552 UTC [27] LOG:  checkpoint starting: time", "info"},
		{"Postgres statement", "2026-01-02 03:04:05.552 UTC [27] STATEMENT:  SELECT 1 AS ERROR", "info"},
		{"Postgres detail", "2026-01-02 03:04:05.552 UTC [27] DETAIL:  Key exists.", "info"},
		{"Postgres hint", "2026-01-02 03:04:05.552 UTC [27] HINT:  WARNING ahead", "info"},
		{"Postgres fatal", "2026-01-02 03:04:05.552 UTC [27] FATAL:  the database system is starting up", "error"},
		{"LOG as a word", "the LOG is full", ""},
		{"colours", esc + "36m2026-01-02T03:04:05+01:00" + esc + "0m [" + esc + "38;5;119mMONITOR" + esc + "0m] " + esc +
			"33mWARN:" + esc + "0m Monitor #12 'Web': Failing: getaddrinfo ENOTFOUND x.example.com", "warn"},
		{"the first one wins", "2026-01-02T03:04:05.332+01:00 " + esc + "32m common.go:125 ▶ NOTICE" + esc + `0m [Job "x" (215f)] ` +
			"StdErr: 2026-01-02 03:04:05.328 tool[1:1] ERROR(+[Folder default]): default 'X' is not configured.", "info"},
		{"followed by a bracket", "2026-01-02 03:04:05.328 tool[664629:664629] ERROR(+[Folder default]): default 'X' is not configured.", "error"},
		{"bracketed", "[Info] ReleaseSearchService: Searching", "info"},
		{"bracketed, small", "2026/01/02 03:04:05 [error] 29#29: *1 connect() failed", "error"},
		{"bracketed, capitals", "[INFO] 2026/01/02 03:04:05 [Unpackerr] Queue: 0 waiting, 0 failed", "info"},
		{"bracketed, short", "[03:04:05 INF] Started", "info"},
		{"piped", "2026-01-02 03:04:05.1 | DEBUG | app.module:func text", "debug"},
		{"piped, no spaces", "2026-01-02|TRACE|x", "debug"},
		{"dashes", "2026-01-02 03:04:05,123 - app - CRITICAL - down", "error"},
		{"counted", "WARN[0012] disk nearly full", "warn"},
		{"short words", "03:04PM WRN slow", "warn"}, {"ERR", "03:04PM ERR failed", "error"},
		{"PANIC", "PANIC: boom", "error"}, {"EMERG", "EMERG no memory", "error"},
		{"a single word", "ERROR", "error"},

		{"empty", "", ""}, {"text", "started", ""}, {"no UTF-8", "\xff\xfe", ""},
		{"a sentence", "an error happened, no warning: panic", ""},
		{"capitalised", "Error: something", ""},
		{"part of a word", "ERRORS MY_ERROR ERROR_CODE NOERROR ERR2 x.ERROR ERROR=1 /ERROR", ""},
		{"behind a double quote", `said "x" ERROR`, ""}, {"behind a single quote", "can't ERROR", ""},
		{"right before a quote", `ERROR"x"`, ""},
		{"JSON", `{"level":"error","msg":"[ERROR] ERROR"}`, ""},
		{"a URL parameter", "GET /x?level=error&level=error [200]", ""},
		{"too far in", strings.Repeat("abcd ", 40) + "ERROR", ""},
		{"just near enough", strings.Repeat("abcd ", 38) + "ERROR x yz", "error"},
		{"cut in two", strings.Repeat("a", 194) + " ERRORS", ""},
		{"cut in two behind a bracket", strings.Repeat("a", 194) + "|ERRORS", ""},
		{"tabs only", "2026-01-02T03:04:05Z\tERROR\t" + strings.Repeat("abcd\t", 50), "error"},
		{"pipes only", "2026-01-02|WARN|" + strings.Repeat("a", 300), "warn"},
		{"near enough behind colours", strings.Repeat(esc+"32m", 30) + "ERROR x", "error"},
		{"colours only", strings.Repeat(esc+"32m", 200) + "ERROR", ""},

		{"Traefik", `192.0.2.7 - - [02/Jan/2026:03:04:05 +0000] "GET /ERROR?level=error HTTP/2.0" 502 11 "-" "[ERROR] ERROR level=error" 9 "web@docker" "http://192.0.2.1:80" 3ms`, ""},
		{"nginx, user", `192.0.2.7 - ERROR [02/Jan/2026:03:04:05 +0000] "GET / HTTP/1.1" 401 0 "-" "curl"`, ""},
		{"Apache, user level", `web:80 192.0.2.7 - level=error [02/Jan/2026:03:04:05 +0000] "GET / HTTP/1.1" 401 0`, ""},
		{"nginx, long user", "192.0.2.7 - ERROR " + strings.Repeat("x", 2000) + ` [02/Jan/2026:03:04:05 +0000] "GET / HTTP/1.1" 401 0`, ""},
		{"HAProxy, captured header", `192.0.2.7:4711 [02/Jan/2026:03:04:05.123] web app/srv1 0/0/1/2/3 200 512 - - ---- 1/1/0/0/0 0/0 {x| ERROR } "GET / HTTP/1.1"`, ""},
		{"IPv6", `2001:db8::1 - WARN [02/Jan/2026:03:04:05 +0000] "GET / HTTP/1.1" 200 5`, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := Raw(tt.text)
			if got != tt.want {
				t.Errorf("Raw(%q) = %q, want %q", tt.text, got, tt.want)
			}
			if Named(got) != got {
				t.Errorf("%q is not a canonical name", got)
			}
		})
	}
}

func TestStated(t *testing.T) {
	const access = ` [02/Jan/2026:03:04:05 +0000] "GET / HTTP/1.1" 401 0`
	for _, tt := range []struct {
		name, text, want string
		structured       bool
	}{
		{"log.level", `{"level":"info","log.level":"error"}`, Error, true},
		{"nested log.level", `{"log":{"level":"warn"},"lvl":"info"}`, Warn, true},
		{"unknown log.level", `{"log.level":"loud","level":"error"}`, Error, true},
		{"level", `{"level":"error","ts":1798000000.1,"msg":"INFO"}`, Error, true},
		{"lvl", `{"lvl":"TRACE"}`, Debug, true},
		{"level too deep", `{"request":{"level":"error"},"log":{"lvl":"error"}}`, "", false},
		{"level as a number", `{"level":50}`, "", false},
		{"truncated JSON", `{"level":"error","msg":"x`, "", false},
		{"logfmt", `time="2026-01-02T03:04:05Z" level=info msg="[ERROR]"`, Info, true},
		{"logfmt, lvl", "ts=1 lvl=warn", Warn, true},
		{"bracketed", "2026/01/02 03:04:05 [error] 29#29: x", Error, true},
		{"structured behind a word", "INFO x [ERROR] y", Info, false},
		{"brackets behind text", "Invalid user [ERROR] from 1.2.3.4", "", false},
		{"logfmt behind text", "Invalid user level=error from 1.2.3.4", "", false},
		{"logfmt behind a word in msg", "msg=for user level=debug", "", false},
		{"logfmt behind a time", "2026-01-02 03:04:05 level=error", "", false},
		{"logfmt, level first", "level=warn msg=x", Warn, true},
		{"logfmt, quoted values", `a="b \" level=debug" c="" level="error" msg=x`, Error, true},
		{"logfmt in an open quote", `msg="x level=error`, "", false},
		{"logfmt behind a half quote", `a="b"c level=error`, "", false},
		{"logfmt, a longer value", "level=error-ish", "", false},
		{"brackets behind a time", "2026-01-02T03:04:05.1Z [ERROR] x", Error, true},
		{"brackets behind a name", "[main] [ERROR] x", "", false},
		{"word behind a plain time", "2026-01-02 03:04:05,123 | ERROR | x", Error, false},
		{"part of a path", "1.2.3.4 /ERROR x", "", false},
		{"syslog's names", `{"log.level":"Emergency"}`, Error, true},
		{"syslog's names, alert", `{"log.level":"alert"}`, Error, true},
		{"syslog's names, emerg", `{"level":"emerg"}`, Error, true},
		{"syslog's names, crit", `{"log":{"level":"CRIT"}}`, Error, true},
		{"syslog's names, warning", `{"log.level":"Warning"}`, Warn, true},
		{"syslog's names, notice", `{"log.level":"notice"}`, Info, true},
		{"trace", `{"log.level":"trace"}`, Debug, true},
		{"first word", "ERROR: disk full", Error, false},
		{"first word, coloured", "\x1b[33mWARN\x1b[0m slow", Warn, false},
		{"first word, indented", "  FATAL x", Error, false},
		{"later word", "Invalid user ERROR from 203.0.113.9", "", false},
		{"word behind a time", `time="2026-01-02T03:04:05Z" ERROR x`, "", false},
		{"word in a bracket", "[ERROR x]", "", false},
		{"small first word", "error: x", "", false},
		{"behind a quote", `x "[ERROR] level=error"`, "", false},
		{"access log, user", "192.0.2.7 - [ERROR]" + access, "", false},
		{"access log, first word", "ERROR" + access, "", false},
		{"empty", "", "", false},
	} {
		if got, structured := Stated(tt.text); got != tt.want || structured != tt.structured {
			t.Errorf("%s: Stated(%q) = %q, %t, want %q, %t", tt.name, tt.text, got, structured, tt.want, tt.structured)
		}
	}
}

func TestAbove(t *testing.T) {
	order := []string{"", Debug, Info, Warn, Error}
	for i, a := range order {
		for j, b := range order {
			if got := Above(a, b); got != (i > j) {
				t.Errorf("Above(%q, %q) = %t", a, b, got)
			}
		}
	}
}

func TestPrintable_clean(t *testing.T) {
	const s = "2026-12-24 [32m é\tup\n"
	if got := Printable(s); got != s {
		t.Errorf("Printable(%q) = %q", s, got)
	}
	if n := testing.AllocsPerRun(100, func() { Printable(s) }); n != 0 {
		t.Errorf("%v allocations for a message without escapes", n)
	}
}

func TestPrintable_control(t *testing.T) {
	for in, want := range map[string]string{
		"\x1b[1;38;5;196mred\x1b[m x": "red x",
		"\x1b[2K\x1b[?25lup":          "up", // no colours, but the same form
		"up\x1b":                      "up",
		"up\x1b[32":                   "up",
		"\x1b[3\x1b[0m up":            "[3 up", // malformed: only its ESC goes
		"a\x00b\x07\x7f c\u009b":      "ab c",
		"a\tb\r\nc\u0085d":            "a\tb\r\nc\u0085d",
		"\xff\x1b[0m\x80":             "\xff\x80",
	} {
		if got := Printable(in); got != want {
			t.Errorf("Printable(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNamed(t *testing.T) {
	for name, want := range map[string]string{
		"debug": Debug, "DEBUG": Debug, "info": Info, "Info": Info, "warn": Warn, "WARNING": Warn,
		"error": Error, "Err": Error, "fatal": Error, "critical": Error, "PANIC": Error,
		"": "", "trace": "", "notice": "", "errors": "", " error": "", "30": "",
	} {
		if got := Named(name); got != want {
			t.Errorf("Named(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestSpellings(t *testing.T) {
	for _, level := range []string{Debug, Info, Warn, Error} {
		names := Spellings(level)
		if len(names) == 0 || names[0] != level {
			t.Errorf("Spellings(%q) = %q, want itself first", level, names)
		}
		for _, n := range names {
			if got := Named(n); got != level {
				t.Errorf("Named(%q) = %q, want %q", n, got, level)
			}
		}
	}
	for _, level := range []string{"", "warning", "trace"} {
		if names := Spellings(level); names != nil {
			t.Errorf("Spellings(%q) = %q, want none", level, names)
		}
	}
}

func TestOfJSON(t *testing.T) {
	for _, tt := range []struct{ name, text, want string }{
		{"flat", `{"@timestamp":"2026-01-02T03:04:05Z","log.level":"error","message":"x"}`, Error},
		{"nested", `{"message":"x","log":{"logger":"a","level":"warn"},"n":1}`, Warn},
		{"another spelling", `{"log.level":"WARNING"}`, Warn},
		{"escaped", `{"log\u002elevel":"\u0065rror"}`, Error},
		{"whitespace around", " \t{ \"log.level\" : \"info\" }\r\n", Info},
		{"invalid UTF-8 elsewhere", "{\"message\":\"\xff\",\"log.level\":\"debug\"}", Debug},
		{"long line", `{"message":"` + strings.Repeat("x", 100_000) + `","log.level":"error"}`, Error},

		{"last wins", `{"log.level":"error","log.level":"info"}`, Info},
		{"last wins, nested behind flat", `{"log.level":"error","log":{"level":"info"}}`, Info},
		{"last wins, flat behind nested", `{"log":{"level":"info"},"log.level":"error"}`, Error},
		{"last wins, unknown", `{"log.level":"error","log.level":"loud"}`, ""},
		{"null is no value", `{"log.level":"error","log.level":null}`, Error},
		{"an object is no value", `{"log.level":"error","log":{"level":{"level":"info"}}}`, Error},

		{"unknown value", `{"log.level":"loud"}`, ""}, {"syslog's name", `{"log.level":"alert"}`, ""},
		{"number", `{"log.level":30}`, ""}, {"bool", `{"log":{"level":true}}`, ""},
		{"null", `{"log.level":null}`, ""}, {"array", `{"log.level":["error"]}`, ""},
		{"log is no object", `{"log":"error"}`, ""},
		{"no such member", `{"level":"error","message":"log.level"}`, ""},
		{"too deep", `{"a":{"log.level":"error","log":{"level":"error"}}}`, ""},
		{"nested twice", `{"log":{"log":{"level":"error"},"log.level":"error"}}`, ""},
		{"empty object", `{}`, ""},

		{"empty", "", ""}, {"text", `ERROR {"log.level":"error"}`, ""}, {"array of objects", `[{"log.level":"error"}]`, ""},
		{"truncated", `{"log.level":"error","message":"x`, ""}, {"truncated behind a value", `{"log.level":"error"`, ""},
		{"truncated in the nested object", `{"log":{"level":"error"`, ""},
		{"text behind it", `{"log.level":"error"} x`, ""}, {"a second object", `{"log.level":"error"}{}`, ""},
		{"braces only", "{log.level: error}", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := OfJSON(tt.text); got != tt.want {
				t.Errorf("OfJSON(%.200q) = %q, want %q", tt.text, got, tt.want)
			}
		})
	}
}
