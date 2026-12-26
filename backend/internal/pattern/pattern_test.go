package pattern

import (
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestMask(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"address and spaced duration", "dial 10.0.3.7:5432 failed after 312 ms", "dial <*> failed after <*>"},
		{"address and glued duration", "dial 10.0.3.9:5432 failed after 1.5s", "dial <*> failed after <*>"},
		{"count", "sync finished with 12 skipped items", "sync finished with <*> skipped items"},
		{"uuid", "session 6f1c2a9e-8b1d-4c3a-9f7e-2d5b1a0c4e77 not found", "session <*> not found"},
		{"quoted", `prefix list "AS64496-v4" unchanged, skipping`, "prefix list <*> unchanged, skipping"},
		{"percent", "checkpoint complete: wrote 143 buffers (0.9%)", "checkpoint complete: wrote <*> buffers (<*>)"},

		{"empty", "", ""},
		{"only whitespace", " \t\n", ""},
		{"no variables", "server started", "server started"},
		{"one variable", "42", "<*>"},
		{"only variables", "42 10.0.0.1 1.5s", "<*> <*> <*>"},
		{"whitespace collapses", "  a \t\n b\u00a0 c ", "a b c"},

		{"RFC 3339", "2026-12-24T09:30:00Z up", "<*> up"},
		{"RFC 3339 fraction and offset", "2026-12-24T09:30:00.123456789+01:00 up", "<*> up"},
		{"date and time", "2026-12-24 09:30:00.123 up", "<*> up"},
		{"date and time, comma", "2026-12-24 09:30:00,123 up", "<*> up"},
		{"date, time, UTC", "2026-12-24 09:30:00.123 UTC [12] LOG: up", "<*> [<*>] LOG: up"},
		{"slashed date", "2026/12/24 09:30:00 up", "<*> up"},
		{"date alone", "report for 2026-12-24 written", "report for <*> written"},
		{"clock alone", "09:30:00.123 INF up", "<*> INF up"},
		{"syslog", "Dec 24 09:30:00 host up", "<*> host up"},
		{"syslog, padded day", "Dec  4 09:30:00 host up", "<*> host up"},
		{"month without a time", "Dec holidays", "Dec holidays"},
		{"time in brackets", "[2026-12-24T09:30:00Z] up", "[<*>] up"},

		{"uuid, upper case", "id=6F1C2A9E-8B1D-4C3A-9F7E-2D5B1A0C4E77", "id=<*>"},
		{"uuid starting with a letter", "id af1c2a9e-8b1d-4c3a-9f7e-2d5b1a0c4e77.", "id <*>."},

		{"ipv6", "peer 2001:db8::1 down", "peer <*> down"},
		{"ipv6 loopback with port", "listen [::1]:8080", "listen [<*>]:<*>"},
		{"ipv6 before a colon", "fe80::1: timeout", "<*>: timeout"},
		{"ipv6 mapped", "peer ::ffff:10.0.0.1 down", "peer <*> down"},
		{"scope operator", "std::add failed", "std::add failed"},
		{"ipv4", "peer 10.0.0.1 down", "peer <*> down"},
		{"ipv4 before a colon", "10.0.0.1: timeout", "<*>: timeout"},
		{"ipv4 network", "route 10.0.0.0/8 added", "route <*>/<*> added"},

		{"0x hex", "at 0x7f, 0xC000ABCD", "at <*>, <*>"},
		{"bare hex", "commit 4f2a91bc built", "commit <*> built"},
		{"digest", "sha256:" + strings.Repeat("ab12", 32), "sha256:<*>"},
		{"hex without a digit", "deadbeef feedface", "deadbeef feedface"},
		{"short hex", "commit 4f2a91b built", "commit 4f2a91b built"},

		{"durations", "312ms 1.5s 2m3s 1h2m3.5s 10µs 10μs 4 µs", "<*> <*> <*> <*> <*> <*> <*>"},
		{"unit is only the start of a word", "3 minutes, 5 servers", "<*> minutes, <*> servers"},

		{"signs", "offset -5, +0.25, x-5", "offset <*>, <*>, x-<*>"},
		{"range", "3-5", "<*>-<*>"},
		{"exponent", "rate 1.5e+06", "rate <*>"},
		{"dotted version", "version 1.27.4", "version <*>"},
		{"eight digits with a fraction", "sum 12345678.5", "sum <*>"},
		{"very long number", strings.Repeat("1", 200), "<*>"},
		{"after punctuation", "a=1 b:2 #3 (4) [5] {6,7}", "a=<*> b:<*> #<*> (<*>) [<*>] {<*>,<*>}"},
		{"identifiers keep digits", "http2 sha256 v1 x_12 utf8mb4", "http2 sha256 v1 x_12 utf8mb4"},

		{"glued unit", "12MB, 30d, 4k, 200OK, 3x, 12µA, 5über", "<*>, <*>, <*>, <*>, <*>, <*>, <*>"},
		{"glued unit, decimal", "143.2MB, 1.5GiB", "<*>, <*>"},
		{"glued unit, signed", "delta -12MB, +1.5k", "delta <*>, <*>"},
		{"glued unit in a sentence", "wrote 143.2MB in 12 files", "wrote <*> in <*> files"},
		{"spaced word", "5 seconds", "<*> seconds"},
		{"integer, then more than 4 letters", "5abcde 5minutes", "5abcde 5minutes"},
		{"integer, then letters and digits", "3x4 4f2a 12MB_x", "3x4 4f2a 12MB_x"},
		{"decimal, then more than 4 letters", "143.2abcdef done", "<*> done"},
		{"decimal, then letters and digits", "1.5x12 1.27.4rc1", "<*> <*>"},
		{"exponent is no unit", "5e+3 1.5e-7", "<*> <*>"},
		{"path starting like a unit", "read 4k/a.mp4 at 10MB/s", "read <*> at <*>"},

		{"single quotes", "user 'bob smith' gone", "user <*> gone"},
		{"empty quotes", `name=""`, "name=<*>"},
		{"escaped quote", `msg="a \"b\" c" done`, "msg=<*> done"},
		{"apostrophe", "can't open, won't retry", "can't open, won't retry"},
		{"apostrophe in quotes", "error 'can't open' seen", "error <*> seen"},
		{"unclosed quote", `bad "input`, `bad "input`},

		{"absolute path", "open /var/lib/x: denied", "open <*>: denied"},
		{"relative path", "at a/b/c.go:12", "at <*>:<*>"},
		{"dotted path", "read ./a, ../b/c, ~/d", "read <*>, <*>, <*>"},
		{"path ends a sentence", "wrote /var/lib/x.tar.gz.", "wrote <*>."},
		{"path with dashes", "read foo-bar/baz ok", "read <*> ok"},
		{"one segment", "GET /health ok", "GET /health ok"},
		{"slash alone", "GET / ok", "GET / ok"},
		{"url", "GET https://example.org:8443/a?b=1&c=2, retry", "GET <*>, retry"},
		{"url in parentheses", "(see http://example.org)", "(see <*>)"},

		{"touching variables are one", `"a"'b'"c"`, "<*>"},
		{"number, then path", "24/Dec/2026", "<*>"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Mask(tt.in); got != tt.want {
				t.Errorf("Mask(%q)\n got %q\nwant %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestMask_control(t *testing.T) {
	for in, want := range map[string]string{
		"\x1b[2m2026-12-24T09:30:00.123Z\x1b[0m \x1b[32m INFO\x1b[0m started": "<*> INFO started",
		"\x1b[32m17\x1b[0m items":     "<*> items",
		"\x1b[1;38;5;196mred\x1b[m x": "red x",
		"\x1b[2K\x1b[?25lup":          "up", // no colours, but the same form
		"up\x1b":                      "up",
		"up\x1b[":                     "up",
		"up \x1b[32":                  "up",
		"\x1b[3\x1b[0m up":            "[<*> up", // malformed: only its ESC goes
		"\x1b[é up":                   "[é up",
		"a\x00b\x07\x7f c\u009b":      "ab c",
		"a\tb\r\nc\u0085d":            "a b c d",
		"\xff\x1b[0m\x80":             "\xff\x80",
		"\x1b[0m":                     "",
	} {
		if got := Mask(in); got != want {
			t.Errorf("Mask(%q)\n got %q\nwant %q", in, got, want)
		}
	}
}

func TestPrintable_clean(t *testing.T) {
	const s = "2026-12-24 [32m é\tup\n"
	if got := printable(s); got != s {
		t.Errorf("printable(%q) = %q", s, got)
	}
	if n := testing.AllocsPerRun(100, func() { printable(s) }); n != 0 {
		t.Errorf("%v allocations for a message without escapes", n)
	}
}

func TestMask_cut(t *testing.T) {
	x := func(n int) string { return strings.Repeat("x", n) }
	tests := []struct{ name, in, want string }{
		{"fits exactly", x(MaxTemplate), x(MaxTemplate)},
		{"one word too long", x(MaxTemplate + 1), x(MaxTemplate)},
		{"rune ends at the border", x(MaxTemplate-2) + "éé", x(MaxTemplate-2) + "é"},
		{"rune across the border", x(MaxTemplate-1) + "é", x(MaxTemplate - 1)},
		{"4-byte rune across the border", x(MaxTemplate-3) + "\U0001F409 y", x(MaxTemplate - 3)},
		{"space at the border", x(MaxTemplate-1) + " y", x(MaxTemplate - 1)},
		{"measured after masking", strings.Repeat("9", MaxTemplate) + " y", "<*> y"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Mask(tt.in)
			if got != tt.want {
				t.Errorf("got %d bytes %q, want %d bytes", len(got), got, len(tt.want))
			}
			if !utf8.ValidString(got) {
				t.Error("not valid UTF-8")
			}
		})
	}
}

func FuzzMask(f *testing.F) {
	for _, s := range []string{"", "a 1", `"`, "'a", "\xff\x80", "::", "1.", "a://", "Dec 24 09:30:00", "\\", "0x", "-1",
		"\x1b[32m17\x1b[0m", "\x1b["} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		got := Mask(s)
		if len(got) > MaxTemplate {
			t.Errorf("%d bytes", len(got))
		}
		if utf8.ValidString(s) && !utf8.ValidString(got) {
			t.Errorf("Mask(%q) = %q: not valid UTF-8", s, got)
		}
	})
}

func BenchmarkMask(b *testing.B) {
	for name, s := range map[string]string{
		"line":   `2026-12-24T09:30:00.123Z ERROR dial 10.0.3.7:5432 failed after 312 ms, session 6f1c2a9e-8b1d-4c3a-9f7e-2d5b1a0c4e77 path=/var/lib/x "a b"`,
		"dashes": strings.Repeat("a-", 128<<10),
		"quotes": strings.Repeat(`'a`, 128<<10),
		"digits": strings.Repeat("1", 256<<10),
		"spaces": strings.Repeat(" ", 256<<10),
		"units":  strings.Repeat("1k-", 87<<10),
		"dotted": strings.Repeat("1.", 128<<10),
		"escape": strings.Repeat("\x1b[1", 87<<10),
	} {
		b.Run(name, func(b *testing.B) {
			b.SetBytes(int64(len(s)))
			for b.Loop() {
				Mask(s)
			}
		})
	}
}

func TestID(t *testing.T) {
	base := ID("trakk", "error", "dial <*> failed", false)
	if !regexp.MustCompile(`^[0-9a-f]{16}$`).MatchString(base) {
		t.Errorf("ID = %q, want 16 lower-case hex characters", base)
	}
	if again := ID("trakk", "error", "dial <*> failed", false); again != base {
		t.Errorf("same input: %q, then %q", base, again)
	}
	for name, other := range map[string]string{
		"app":      ID("netra", "error", "dial <*> failed", false),
		"level":    ID("trakk", "warn", "dial <*> failed", false),
		"template": ID("trakk", "error", "dial <*> refused", false),
		"raw":      ID("trakk", "error", "dial <*> failed", true),
	} {
		if other == base {
			t.Errorf("another %s gives the same ID", name)
		}
	}
	if ID("ab", "c", "t", false) == ID("a", "bc", "t", false) {
		t.Error("app and level run into each other")
	}
	if ID("a", "bc", "d", false) == ID("a", "b", "cd", false) {
		t.Error("level and template run into each other")
	}
}

// The IDs are stored: a change of the derivation orphans every pattern.
func TestID_fixed(t *testing.T) {
	// printf 'trakk\0error\0dial <*> failed\0%s' 0 | sha256sum
	if got, want := ID("trakk", "error", "dial <*> failed", false), "a053ef4ea762de20"; got != want {
		t.Errorf("ID = %q, want %q", got, want)
	}
}

func TestOverflow(t *testing.T) {
	got := Overflow("trakk")
	if !regexp.MustCompile(`^[0-9a-f]{16}$`).MatchString(got) {
		t.Errorf("Overflow = %q, want 16 lower-case hex characters", got)
	}
	if Overflow("trakk") != got {
		t.Error("not stable")
	}
	if Overflow("netra") == got {
		t.Error("the same for two apps")
	}
	if ID("trakk", "", OverflowTemplate, false) == got {
		t.Error("equals an ordinary pattern's ID")
	}
}
