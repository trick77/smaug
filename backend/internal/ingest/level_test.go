package ingest

import (
	"strings"
	"testing"

	"github.com/trick77/smaug/internal/logdb"
)

func TestRawLevel(t *testing.T) {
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
			got := rawLevel(tt.text)
			if got != tt.want {
				t.Errorf("rawLevel(%q) = %q, want %q", tt.text, got, tt.want)
			}
			if got != "" && logdb.LevelOf(got).String() != got {
				t.Errorf("%q is not one of logdb's names", got)
			}
		})
	}
}
