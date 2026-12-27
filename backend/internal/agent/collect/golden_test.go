package collect

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/trick77/smaug/internal/agentwire"
)

// goldenLong is the text length from which the golden holds a text's ends, size and hash only.
const goldenLong = 1 << 10

// goldenFrame is one message as the runtime sends it, its timestamp included.
type goldenFrame struct {
	stream  byte
	payload string
}

// goldenCase is a log of its own: numbering starts over.
type goldenCase struct {
	name   string
	frames []goldenFrame
}

func stampedFrames(msgs ...msg) []goldenFrame {
	fs := make([]goldenFrame, len(msgs))
	for i, m := range msgs {
		fs[i] = goldenFrame{m.stream, m.stamped()}
	}
	return fs
}

// texts is one stdout message per text, a nanosecond apart.
func texts(name string, ts ...string) goldenCase {
	msgs := make([]msg, len(ts))
	for i, s := range ts {
		msgs[i] = msg{at(i), frameStdout, s}
	}
	return goldenCase{name, stampedFrames(msgs...)}
}

// filled is head, x up to size bytes in all, and tail.
func filled(size int, head, tail string) string {
	return head + strings.Repeat("x", size-len(head)-len(tail)) + tail
}

func goldenCases() []goldenCase {
	const limit = agentwire.MaxLineBytes
	cs := []goldenCase{
		texts("plain", "one\n", "GET /x?a=1&b=<2> 200 \"quoted\" back\\slash\n", "tab\tbell\a nul\x00 del\x7f\n", "  spaces  \n"),
		texts("multi-byte", "grüezi wält\n", "€ 𝄞 日本語\n", "e\u0301 \u2028 \ufeff\n", "\ufffd as sent\n"),
		texts("invalid UTF-8", "a\xffb\n", "\xff\n", "\xff", "a\xc3\n", "a\xe2\x82\n", "a\xf0\x9d\x84\n", "a\xf0\x9d\x84",
			"\xe2\x82x\xc3y\n", "\xc0\xaf \xed\xa0\x80 \xf5\x80\x80\x80 \x80\x80\n", "ends in \xc3", "\xe2\x82\r\n"),
		texts("line ends", "lf\n", "crlf\r\n", "none", "cr\r", "cr cr lf\r\r\n", "lf lf\n\n", "lf cr\n\r", "a\nb\r\nc\n"),
		texts("empty", "\n", "\r\n", "", "\r", " \n"),
		{"empty with equal timestamps", stampedFrames(msg{at(1), 1, "\n"}, msg{at(1), 1, "\n"}, msg{at(1), 1, ""})},
		{"both streams", stampedFrames(
			msg{at(1), 1, "a\n"}, msg{at(1), 2, "b\n"}, msg{at(1), 1, "c\n"}, msg{at(1), 2, "d\n"}, msg{at(1), 2, "e\n"},
			msg{at(1), 1, "f\n"}, msg{at(2), 2, "g\n"}, msg{at(1), 1, "h\n"}, msg{at(2), 1, "i\n"}, msg{at(3), 1, "j\n"},
			msg{at(2), 2, "k\n"}, msg{at(1), 2, "back\n"}, msg{at(1), 2, "back again\n"}, msg{at(2), 2, "l\n"})},
		{"timestamps", []goldenFrame{
			{1, "2026-12-24T10:00:00Z whole second\n"}, {1, "2026-12-24T10:00:00.5Z short fraction\n"},
			{1, "2026-12-24T11:00:00.500000000+01:00 the same in another zone\n"},
			{1, "2026-12-24T10:00:01.000000001Z  two spaces\n"}, {1, "2026-12-24T10:00:02Z \n"},
			{1, "2026-12-24T10:00:03Z"}, {1, "2026-12-24 10:00:04 unreadable\n"}, {1, "word\n"}, {1, "\n"}, {1, ""},
			{1, " leading space\n"}, {1, strings.Repeat("z", maxStamp+9) + " late space\n"},
			{2, "stderr has none yet\n"}, {2, "2026-12-24T10:00:01Z behind\n"}, {2, "own\n"}}},
		{"first without a timestamp", []goldenFrame{{1, "unstamped\n"}}},

		texts("one full line", strings.Repeat("a", limit)+"\n", strings.Repeat("a", limit)),
		{"long ASCII", stampedFrames(msg{at(1), 1, strings.Repeat("0123456789", 5000) + "\r\n"}, msg{at(1), 1, "next\n"})},
		texts("one over", strings.Repeat("a", limit)+"b\n", strings.Repeat("a", limit)+"\r\r\n"),
		texts("long multi-byte", strings.Repeat("ä", limit)+"\n", "x"+strings.Repeat("ä", limit)+"\n",
			strings.Repeat("€", limit)+"\n", "x"+strings.Repeat("€", limit)+"\n", "xx"+strings.Repeat("€", limit)+"\n",
			strings.Repeat("𝄞", limit)+"\n", "xxx"+strings.Repeat("𝄞", limit)+"\n"),
		texts("rune at the cut", strings.Repeat("a", limit-1)+"€b\n", strings.Repeat("a", limit-3)+"€b\n",
			strings.Repeat("a", limit-3)+"𝄞b\n", strings.Repeat("a", limit-1)+"\xe2\x82\n", strings.Repeat("a", limit)+"€\n"),
		texts("long invalid", strings.Repeat("\xff", limit)+"\n", strings.Repeat("a", limit-1)+"\xffb\n"),
		texts("text grown by the mask", filled(limit, "://u:p@h ", ""), filled(limit, "a://u:p@h ", "\n"),
			filled(limit-7, "a://u:p@h ", "\n"), filled(limit-6, "a://u:p@h ", "\n"), filled(limit-5, "a://u:p@h ", "\n")),
		texts("JSON grown by the mask", filled(limit, `{"message":"a://u:p@h `, `"}`),
			filled(limit-7, `{"message":"a://u:p@h `, `"}`), filled(limit-6, `{"message":"a://u:p@h `, `"}`),
			filled(limit, `{"message":"[redacted] a://u:p@h `, `","b":"a://u:p@h"}`)),
	}

	// Built from parts: a secret scan must not take them for real.
	b43 := strings.Repeat("aB3-_", 8) + "xyA"
	b52 := strings.Repeat("ab27", 13)
	ghp, sk := "gh"+"p_"+strings.Repeat("aB3", 12), "s"+"k-"+strings.Repeat("aB3-_", 5)
	jwt := "ey" + "Jhbn0.eyJzdWIi.c2ln-_"
	for _, s := range []struct{ name, secret string }{
		{"url", "postgres://user:pw@db:5432/x?a=1"}, {"bearer", "Bearer abc.def-123=="}, {"github", ghp}, {"sk", sk},
		{"jwt", jwt}, {"agt", "agt_" + b43}, {"api", "api_" + b43}, {"flow", "flow_" + b52},
	} {
		v := s.secret
		cs = append(cs, texts("secret "+s.name, v, "start "+v+" end\n", "a="+v+",b="+v+"\n", "x"+v+"\n", v+"x\n", "«"+v+"»\n",
			"\x1b[31m"+v+"\x1b[0m\n", `msg="env:\n`+v+`\t`+v+`\r"`+"\n", `\\n`+v+"\n",
			`{"message":"`+v+`"}`+"\n", `{"message":"start `+v+` end","n":1.0,"a":"\u00e4\/<&>"}`+"\n",
			`  {"message":"`+v+`"} `+"\n", "\t{\"labels\":{\"a\":[\"x\",\""+v+"\"]}}\n", `{"`+v+`":1}`+"\n",
			`{"a":"\u001b[31m`+v+`\u001b[0m","b":"one\n`+v+`\ttwo"}`+"\n", `{"a":"one\\n`+v+`"}`+"\n",
			`{"a":"\"`+v+`\"","b":"`+v+` \ud800 \u2028 ü"}`+"\n", `{"a":"`+v+`"`+"\n", `["`+v+`"]`+"\n", `"`+v+`"`+"\n",
			// Any letter may be escaped, the ones a shape starts with too.
			`{"a":"`+fmt.Sprintf(`\u%04x`, v[0])+v[1:]+`"}`+"\n", `{"a":"`+v[:2]+fmt.Sprintf(`\u%04X`, v[2])+v[3:]+`"}`+"\n"))
	}
	return append(cs,
		texts("secret escaped in JSON", `{"a":"postgres:\/\/user:pw@db\/x"}`, `{"a":"postgres\u003a//user:pw@db/x"}`,
			`{"a":"postgres:/\u002fuser:pw\u0040db/x"}`, `{"a":"Bearer\tabc \"<q>\""}`, `{"a":"Bearer\u0020abc"}`,
			`{"a":"p\u0061ss agt\u005f`+b43+`"}`, `{"a":"api\u005F`+b43+`"}`, `{"a":"flow\u005f`+b52+`"}`,
			`{"a":"s\u006b-`+sk[3:]+`"}`, `{"a":"gh\u0070_`+ghp[4:]+`"}`, `{"a":"`+jwt[:7]+`\u002e`+jwt[8:]+`"}`),
		texts("secret at the edges", `postgres://u:a\nb@db/x`, `{"url":"postgres://db:5432/x","mail":"a@b"}`,
			`url=postgres://db:5432/x mail=a@b`, `https://host:8080/a@b http://u:p@h/x HTTPS://u:p@h`, `redis://:pw@h rediss://u@h`,
			`postgres://u:p"q@h/x`, `a://u:p@h,b://u:p@h`, `x://u:p@h y://[::1]:80/a@b`, `://u:p@h`, `BEARER abc bearer  abc bearerabc`,
			"Bearer\nabc", "https://api_"+b43+":hunter2@host/x", "http://"+jwt+":p@h"),
		texts("no secret", `api_key agt_web1 flow_session`, "agt_"+b43[1:], "agt_"+b43+"x", "flow_"+b52[1:], "flow_"+b52+"a",
			"sk-short", "disk-"+strings.Repeat("a", 30), "ey"+"Jhbn0.only", `{ "b":1.0, "a":12345678901234567890, "a":"\u00e4\/" }`,
			`{}`, `{`, `{"a":1} x`, `{"a":"\ud83d\ude00 \u20AC"}`, `{"a":"[redacted]"}`),
		texts("secret at the cut", strings.Repeat("a", limit-10)+" "+ghp+"\n", strings.Repeat("a", limit)+ghp+"\n"),
		goldenCase{"secrets on both streams", stampedFrames(msg{at(1), 1, "Bearer abc\n"}, msg{at(1), 2, "Bearer abc\n"},
			msg{at(1), 1, "clean\n"}, msg{at(1), 1, `{"a":"Bearer abc"}` + "\n"})},
	)
}

// goldenLine is how the golden holds an emitted line.
func goldenLine(l agentwire.Line) string {
	text := any(l.Text)
	if len(l.Text) >= goldenLong {
		text = struct {
			Bytes  int    `json:"bytes"`
			Head   string `json:"head"`
			Tail   string `json:"tail"`
			SHA256 string `json:"sha256"`
		}{len(l.Text), strings.ToValidUTF8(l.Text[:40], ""), strings.ToValidUTF8(l.Text[len(l.Text)-40:], ""),
			fmt.Sprintf("%x", sha256.Sum256([]byte(l.Text)))}
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(struct {
		Stream string `json:"stream"`
		TS     string `json:"ts"`
		N      int    `json:"n"`
		Text   any    `json:"text"`
	}{l.Stream, l.TS.Format("2006-01-02T15:04:05.000000000Z07:00"), l.N, text}) // into memory: cannot fail
	return b.String()
}

// emitted is what feed's messages come out as, an error on its own line.
func emitted(feed func(*message) error) string {
	var b strings.Builder
	err := feed(&message{emit: func(l agentwire.Line) error {
		b.WriteString(goldenLine(l))
		return nil
	}})
	if err != nil {
		fmt.Fprintf(&b, "error: %v\n", err)
	}
	return b.String()
}

// written feeds c's messages in the pieces split makes of each.
func (c goldenCase) written(split func(payload []byte) [][]byte) string {
	return emitted(func(m *message) error {
		for _, f := range c.frames {
			m.begin(map[byte]string{frameStdout: out, frameStderr: errOut}[f.stream])
			for _, p := range split([]byte(f.payload)) {
				// A copy that is overwritten after the call: the reader's buffer is reused as well.
				p = bytes.Clone(p)
				if err := m.write(p); err != nil {
					return err
				}
				for i := range p {
					p[i] = '#'
				}
			}
			if err := m.end(); err != nil {
				return err
			}
		}
		return nil
	})
}

func TestGolden_lines(t *testing.T) {
	var all strings.Builder
	for _, c := range goldenCases() {
		var stream []byte
		for _, f := range c.frames {
			stream = append(stream, frame(f.stream, f.payload)...)
		}
		got := emitted(func(m *message) error {
			return readFramed(bufio.NewReaderSize(bytes.NewReader(stream), readBuffer), m)
		})
		fmt.Fprintf(&all, "# %s\n%s", c.name, got)

		// The pieces a message arrives in must not show.
		for _, size := range []int{1, 2, 3, 5, 7, 64, 4096, readBuffer - 1} {
			if other := c.written(func(p []byte) [][]byte { return slices.Collect(slices.Chunk(p, size)) }); other != got {
				t.Errorf("%s: in pieces of %d bytes:\n%.2000s\nwant\n%.2000s", c.name, size, other, got)
			}
		}
		longest := 0
		for _, f := range c.frames {
			longest = max(longest, len(f.payload))
		}
		if longest > goldenLong {
			continue
		}
		for i := range longest {
			if other := c.written(func(p []byte) [][]byte { return [][]byte{p[:min(i, len(p))], p[min(i, len(p)):]} }); other != got {
				t.Errorf("%s: cut in two after %d bytes:\n%s\nwant\n%s", c.name, i, other, got)
			}
		}
	}
	compareGolden(t, "lines.golden", all.String())
}

// The golden cannot hold it: a secret scan would take it for a key.
func TestGolden_keyTooShort(t *testing.T) {
	for n, want := range map[int]bool{19: false, 20: true} {
		key := "s" + "k-" + strings.Repeat("a", n)
		if got, masked := redact(key); masked != want {
			t.Errorf("%d characters: %s, want masked %t", n, got, want)
		}
	}
}

// compareGolden compares got with testdata/file line by line; GOLDEN_UPDATE=1 writes the file instead.
func compareGolden(t *testing.T, file, got string) {
	t.Helper()
	path := filepath.Join("testdata", file)
	if os.Getenv("GOLDEN_UPDATE") == "1" {
		if err := os.WriteFile(path, []byte(got), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (GOLDEN_UPDATE=1 writes it)", err)
	}
	if got == string(raw) {
		return
	}
	gotLines, wantLines, section := strings.Split(got, "\n"), strings.Split(string(raw), "\n"), ""
	for i := range max(len(gotLines), len(wantLines)) {
		var g, w string
		if i < len(gotLines) {
			g = gotLines[i]
		}
		if i < len(wantLines) {
			w = wantLines[i]
		}
		if g != w {
			t.Fatalf("%s:%d (%s) differs, GOLDEN_UPDATE=1 accepts it:\ngot  %s\nwant %s", path, i+1, section, g, w)
		}
		if strings.HasPrefix(w, "# ") {
			section = w
		}
	}
}
