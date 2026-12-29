package ingest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/trick77/smaug/internal/agentwire"
	"github.com/trick77/smaug/internal/logdb"
	"github.com/trick77/smaug/internal/pattern"
)

var t0 = time.Date(2026, 12, 24, 10, 0, 1, 5, time.UTC)

func line(ts time.Time, n int, text string) agentwire.Line {
	return agentwire.Line{TS: ts, N: n, Stream: agentwire.StreamStdout, Text: text}
}

func container(id string, lines ...agentwire.Line) agentwire.ContainerLines {
	return agentwire.ContainerLines{ID: id, Name: "name-" + id, Image: "img", Runtime: "docker", Lines: lines}
}

func batch(cs ...agentwire.ContainerLines) agentwire.Batch {
	return agentwire.Batch{Schema: agentwire.LogsSchema, Containers: cs}
}

// ecs is a valid ECS line with extra members appended.
func ecs(extra string) string {
	return `{"@timestamp":"2026-12-24T10:00:00Z","message":"m"` + extra + `}`
}

func TestConvert_format(t *testing.T) {
	ecsTime := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	manyFields := func(n int) string {
		var sb strings.Builder
		for i := range n {
			fmt.Fprintf(&sb, `,"f%d":1`, i)
		}
		return ecs(sb.String())
	}
	numbered := map[string]string{}
	for i := range logdb.MaxFields - hubFields {
		numbered[fmt.Sprintf("f%d", i)] = "1"
	}
	longName := strings.Repeat("k", logdb.MaxFieldName)
	// Many values under one long parent: short as text, long once flattened.
	var leaves strings.Builder
	for i := range 700 {
		fmt.Fprintf(&leaves, `,"%d":1`, i)
	}
	blownUp := ecs(`,"` + strings.Repeat("p", 120) + `":{` + leaves.String()[1:] + `}`)

	tests := []struct {
		name   string
		text   string
		msg    string            // "" = the text itself
		time   time.Time         // zero = the line's
		fields map[string]string // without the hub's; nil = raw
	}{
		{
			name: "kit's line",
			text: `{"@timestamp":"2026-12-24T10:00:00.123456Z","log.level":"info","message":"started","ecs.version":"1.6.0",` +
				`"service.name":"smaug","service.version":"1.0","labels":{"addr":":8080","n":3}}`,
			msg:  "started",
			time: time.Date(2026, 12, 24, 10, 0, 0, 123456000, time.UTC),
			fields: map[string]string{
				"log.level": "info", "ecs.version": "1.6.0", "service.name": "smaug", "service.version": "1.0",
				"labels.addr": ":8080", "labels.n": "3",
			},
		},
		{
			name: "value types",
			text: ecs(`,"big":12345678901234567890.10,"b":true,"nil":null,"arr":[1, "x"],"o":{"p":{"q":"r"},"nil":null,` +
				`"message":"inner","":1},"empty":"","eo":{}`),
			msg: "m", time: ecsTime,
			fields: map[string]string{
				"big": "12345678901234567890.10", "b": "true", "arr": `[1, "x"]`, "o.p.q": "r", "o.message": "inner", "empty": "",
			},
		},
		{
			name: "reserved and empty keys",
			text: ecs(`,"_time":"x","_msg":"x","_stream":{"a":"x"},"_stream_id":"x","":"x","a":"kept"`),
			msg:  "m", time: ecsTime, fields: map[string]string{"a": "kept"},
		},
		{
			name: "the hub's fields win",
			text: ecs(`,"host":"x","container":"x","container_id":"x","image":"x","stream":"x","format":"x"`),
			msg:  "m", time: ecsTime, fields: map[string]string{},
		},
		{
			name: "last of a repeated name wins",
			text: ecs(`,"a.b":"1","a":{"b":"2"},"c":{"d":"1"},"c.d":"2","message":"last"`),
			msg:  "last", time: ecsTime, fields: map[string]string{"a.b": "2", "c.d": "2"},
		},
		{
			name: "surrounding space and an offset", text: ` {"@timestamp":"2026-12-24T12:00:00+02:00","message":"m"} `,
			msg: "m", time: ecsTime, fields: map[string]string{},
		},
		{
			name: "timestamp 2 days early", text: `{"@timestamp":"2026-12-22T10:00:00Z","message":"m"}`,
			msg: "m", fields: map[string]string{},
		},
		{
			name: "timestamp 2 days late", text: `{"@timestamp":"2026-12-26T10:00:02Z","message":"m"}`,
			msg: "m", fields: map[string]string{},
		},
		{name: "longest name", text: ecs(`,"` + longName + `":1`), msg: "m", time: ecsTime,
			fields: map[string]string{longName: "1"}},
		{name: "most fields", text: manyFields(len(numbered)), msg: "m", time: ecsTime, fields: numbered},

		{name: "text", text: "plain <text>"},
		{name: "blank", text: "  "},
		{name: "no message", text: `{"@timestamp":"2026-12-24T10:00:00Z","msg":"m"}`},
		{name: "empty message", text: `{"@timestamp":"2026-12-24T10:00:00Z","message":""}`},
		{name: "message no string", text: `{"@timestamp":"2026-12-24T10:00:00Z","message":1}`},
		{name: "message in another case", text: `{"@timestamp":"2026-12-24T10:00:00Z","Message":"m"}`},
		{name: "no timestamp", text: `{"message":"m"}`},
		{name: "timestamp no string", text: `{"@timestamp":1,"message":"m"}`},
		{name: "timestamp no RFC 3339", text: `{"@timestamp":"2026-12-24 10:00:00","message":"m"}`},
		{name: "array", text: `[{"@timestamp":"2026-12-24T10:00:00Z","message":"m"}]`},
		{name: "broken", text: `{"@timestamp":"2026-12-24T10:00:00Z","message":"m"`},
		{name: "trailing data", text: ecs("") + "x"},
		{name: "name too long", text: ecs(`,"` + longName + `k":1`)},
		{name: "nested very deep", text: ecs(strings.Repeat(`,"a":{"b":1`, 1000) + strings.Repeat("}", 1000))},
		{name: "too many fields", text: manyFields(len(numbered) + 1)},
		{name: "too large once flattened", text: blownUp},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if len(tt.text) > agentwire.MaxLineBytes {
				t.Fatalf("test line of %d bytes is over the limit itself", len(tt.text))
			}
			want := logdb.Record{Time: t0, Msg: tt.text, Fields: map[string]string{"format": "raw"}}
			if tt.fields != nil {
				want.Fields = maps.Clone(tt.fields)
				want.Fields["format"] = "ecs"
			}
			if tt.msg != "" {
				want.Msg = tt.msg
			}
			if !tt.time.IsZero() {
				want.Time = tt.time
			}
			maps.Copy(want.Fields, map[string]string{
				"host": "h", "container": "name-c", "container_id": "c", "image": "img", "stream": "stdout",
			})
			res := Convert("h", batch(container("c", line(t0, 0, tt.text))), nil)
			if res.Stored != 1 || len(res.Records) != 1 || res.Duplicate != 0 {
				t.Fatalf("result = %+v, want one record", res)
			}
			got := res.Records[0]
			if !got.Time.Equal(want.Time) {
				t.Errorf("time = %v, want %v", got.Time, want.Time)
			}
			if got.Msg != want.Msg || !maps.Equal(got.Fields, want.Fields) {
				t.Errorf("got  %q %v\nwant %q %v", got.Msg, got.Fields, want.Msg, want.Fields)
			}
		})
	}
}

// The rest of a line the runtime cut begins inside whatever a client sent: no level, whether its first piece is in the
// same batch or not. A line in the common format names its level itself.
func TestConvert_levelOfPieces(t *testing.T) {
	const text = "ERROR of a client's choice"
	for _, tt := range []struct {
		name string
		last agentwire.Line
		want string
	}{
		{"a line of its own", line(t0.Add(1), 0, text), "error"},
		{"a rest", line(t0, 1, text), ""},
		{"a common one", line(t0, 1, ecs(`,"log.level":"error"`)), "error"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			full := line(t0, 0, strings.Repeat("x", agentwire.MaxLineBytes))
			for _, in := range [][]agentwire.Line{{full, tt.last}, {tt.last}} {
				res := Convert("h", batch(container("c", in...)), nil)
				if got := res.Records[len(in)-1].Fields["log.level"]; got != tt.want {
					t.Errorf("level behind %d lines = %q, want %q", len(in)-1, got, tt.want)
				}
			}
		})
	}
}

func TestConvert_patterns(t *testing.T) {
	tooMany := ecs(`,"service.name":"flow","log.level":"error","` + strings.Repeat("k", logdb.MaxFieldName+1) + `":1`)
	lines := []struct {
		text string
		want pattern.Candidate
	}{
		{`{"@timestamp":"2026-12-24T10:00:00Z","message":"took 12 ms","log.level":"WARNING","service.name":"flow"}`,
			pattern.Candidate{App: "flow", Level: "warn", Template: "took <*>"}},
		{ecs(`,"service.name":"","log.level":"loud","pattern":"x"`), pattern.Candidate{App: "name-c", Template: "m"}},
		{"", pattern.Candidate{}}, // not stored
		{"ERROR after 3 tries", pattern.Candidate{App: "name-c", Level: "error", Template: "ERROR after <*> tries", Raw: true}},
		{"no error after 3 tries", pattern.Candidate{App: "name-c", Template: "no error after <*> tries", Raw: true}},
		// The store would garble it: raw, so neither its app nor its level counts.
		{tooMany, pattern.Candidate{App: "name-c", Template: pattern.Mask(tooMany), Raw: true}},
	}
	var in []agentwire.Line
	var want []pattern.Candidate
	for i, l := range lines {
		in = append(in, line(t0.Add(time.Duration(i)), 0, l.text))
		if l.text != "" {
			want = append(want, l.want)
		}
	}
	res := Convert("h", batch(container("c", in...)), nil)
	for i := range min(len(want), len(res.Records)) {
		want[i].Time = res.Records[i].Time
	}
	if len(res.Patterns) != len(res.Records) || !reflect.DeepEqual(res.Patterns, want) {
		t.Errorf("%d records with patterns\n%+v, want\n%+v", len(res.Records), res.Patterns, want)
	}
}

// A one-off container has another name on every run, its patterns must not.
func TestConvert_oneOffApp(t *testing.T) {
	for name, want := range map[string]string{
		"ipverse-core-run-0a1b2c3d4e5f":   "ipverse-core",
		"ipverse_core_run_0a1b2c3d4e5f":   "ipverse_core",
		"ipverse-core-1":                  "ipverse-core-1",
		"runner":                          "runner",
		"app-run-1":                       "app-run-1",
		"app-run-0a1b2c3d4e5":             "app-run-0a1b2c3d4e5",
		"app-run-0a1b2c3d4e5f6":           "app-run-0a1b2c3d4e5f6",
		"app-run-0A1B2C3D4E5F":            "app-run-0A1B2C3D4E5F",
		"app-run-0a1b2c3d4e5f-1":          "app-run-0a1b2c3d4e5f-1",
		"dry-run-0a1b2c3d4e5f-x-run-runs": "dry-run-0a1b2c3d4e5f-x-run-runs",
	} {
		c := container("c", line(t0, 0, "x"), line(t0, 1, ecs(`,"service.name":"app-run-0a1b2c3d4e5f"`)))
		c.Name = name
		res := Convert("h", batch(c), nil)
		if got := res.Patterns[0].App; got != want {
			t.Errorf("app of container %q = %q, want %q", name, got, want)
		}
		if got := res.Patterns[1].App; got != "app-run-0a1b2c3d4e5f" { // its own name stays
			t.Errorf("app that names itself = %q", got)
		}
	}
}

// The runs of a one-off container share a stream, the full name stays beside it. Only the hub sets container_run.
func TestConvert_oneOffContainer(t *testing.T) {
	const run, unit = "app-run-0a1b2c3d4e5f", "unit-run-0a1b2c3d4e5f"
	lines := func() []agentwire.Line {
		return []agentwire.Line{line(t0, 0, "x"), line(t0, 1, ecs(`,"container_run":"y"`))}
	}
	named := func(name string) agentwire.ContainerLines {
		c := container("c", lines()...)
		c.Name = name
		return c
	}
	for _, tt := range []struct {
		name                string
		in                  agentwire.ContainerLines
		container, run, app string
	}{
		{"one-off", named(run), "app", run, "app"},
		{"one-off of a service named like one", named(run + "-run-ffffffffffff"), run, run + "-run-ffffffffffff", run},
		{"normal", named("app-1"), "app-1", "", "app-1"},
		{"journal", journalOf(unit, lines()...), unit, "", "unit"},
	} {
		res := Convert("h", batch(tt.in), nil)
		if len(res.Records) != 2 {
			t.Fatalf("%s: %d records, want 2", tt.name, len(res.Records))
		}
		for i, rec := range res.Records {
			got, has := rec.Fields["container_run"]
			if rec.Fields["container"] != tt.container || got != tt.run || has != (tt.run != "") {
				t.Errorf("%s, line %d: container %q, container_run %q (%v), want %q, %q", tt.name, i,
					rec.Fields["container"], got, has, tt.container, tt.run)
			}
			if app := res.Patterns[i].App; app != tt.app {
				t.Errorf("%s, line %d: app = %q, want %q", tt.name, i, app, tt.app)
			}
		}
	}
}

// cornerTexts are lines the golden does not hold. fields nil = raw.
func cornerTexts() []struct {
	name, text string
	fields     map[string]string
} {
	type fields = map[string]string
	filler := `,"fill":"` + strings.Repeat("x", 12<<10) + `"`
	deep := func(last string) string { // 63 parents of 2 bytes each
		return ecs(`,` + strings.Repeat(`"a":{`, 63) + last + strings.Repeat("}", 63))
	}
	return []struct {
		name, text string
		fields     map[string]string
	}{
		{"white space in arrays", ecs(",\"a\": \t[ ] ,\"b\":[\r\n1 , [ {\"c\" : 2 } ]\t]\n,\"c\":\t[1]"),
			fields{"a": "[ ]", "b": "[\r\n1 , [ {\"c\" : 2 } ]\t]", "c": "[1]"}},
		{"white space around scalars", ecs(",\"a\" \n:\r\n1.50\t,\"b\": true ,\"c\":\"x\" , \"d\" : null "),
			fields{"a": "1.50", "b": "true", "c": "x"}},
		{"quotes and brackets in an array", ecs(`,"a":["]","\"","\\",{"}":"{"}],"b":1`),
			fields{"a": `["]","\"","\\",{"}":"{"}]`, "b": "1"}},
		{"white space behind the object", ecs(`,"a":1`) + "\r\n\t  \n", fields{"a": "1"}},
		{"invalid UTF-8 before escapes in a key", ecs(",\"\xff\\n\":\"1\",\"o\":{\"\\u0061\xe2\":{\"\xf0\x9f\":2}}"),
			fields{"\ufffd\n": "1", "o.a\ufffd.\ufffd\ufffd": "2"}},
		{"names that are the same once replaced", ecs(",\"\xff\":\"1\",\"\xfe\":\"2\""), fields{"\ufffd": "2"}},
		{"names grown past the limit by U+FFFD", ecs(`,"` + strings.Repeat("\xff", 43) + `":1`), nil},
		{"deep at the name limit", deep(`"ab":"1"`), fields{strings.Repeat("a.", 63) + "ab": "1"}},
		{"deep over the name limit", deep(`"abc":"1"`), nil},
		{"deep, then back up", ecs(`,"a":{"b":{"c":1},"d":2},"e":3`), fields{"a.b.c": "1", "a.d": "2", "e": "3"}},

		{"late unclosed string", ecs(filler + `,"z":"x`), nil},
		{"late bad number", ecs(filler + `,"z":1.`), nil},
		{"late bad escape", ecs(filler + `,"z":"\u12g4"`), nil},
		{"late bad literal", ecs(filler + `,"z":[1,tru]`), nil},
		{"error in a dropped member", ecs(`,"_time":{"a":01}`), nil},
		{"error in a nameless member", ecs(`,"":"\q"`), nil},
		{"late wrong bracket", ecs(filler + `,"z":{"a":1]`), nil},
		{"comma behind the object", ecs("") + ",", nil},
		{"brace behind the object", ecs("") + " }", nil},
		{"null behind the object", ecs("") + "\nnull", nil},
		{"form feed behind the object", ecs("") + "\f", nil},
		{"zero byte behind the object", ecs("") + "\x00", nil},
		{"invalid UTF-8 behind the object", ecs("") + "\xff", nil},
	}
}

func TestConvert_corners(t *testing.T) {
	for _, tt := range cornerTexts() {
		t.Run(tt.name, func(t *testing.T) {
			if len(tt.text) > agentwire.MaxLineBytes {
				t.Fatalf("test line of %d bytes is over the limit itself", len(tt.text))
			}
			rec := newParser().parse(line(t0, 0, tt.text), false)
			want := logdb.Record{Msg: tt.text, Fields: map[string]string{"format": "raw"}}
			if tt.fields != nil {
				want = logdb.Record{Msg: "m", Fields: maps.Clone(tt.fields)}
				want.Fields["format"] = "ecs"
			}
			if rec.Msg != want.Msg || !maps.Equal(rec.Fields, want.Fields) {
				t.Errorf("got  %q %q\nwant %q %q", rec.Msg, rec.Fields, want.Msg, want.Fields)
			}
		})
	}
}

// refFlattener and refParse are the reference: ECS lines read with encoding/json, several times over and slow, but
// plain. The parser must give the same record for every text.
type refFlattener struct {
	message   string
	timestamp string
	fields    map[string]string
	size      int
}

func refParse(l agentwire.Line) (logdb.Record, bool) {
	text := []byte(l.Text)
	start := bytes.TrimLeft(text, " \t\r\n")
	if len(text) > agentwire.MaxLineBytes || len(start) == 0 || start[0] != '{' || !json.Valid(text) {
		return logdb.Record{}, false
	}
	f := refFlattener{fields: map[string]string{}}
	if !f.object("", text) || f.message == "" {
		return logdb.Record{}, false
	}
	ts, err := time.Parse(time.RFC3339, f.timestamp)
	if err != nil {
		return logdb.Record{}, false
	}
	if ts.Sub(l.TS).Abs() > maxSkew {
		ts = l.TS
	}
	return logdb.Record{Time: ts, Msg: f.message, Fields: f.fields}, true
}

func (f *refFlattener) object(prefix string, raw []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if _, err := dec.Token(); err != nil {
		return false
	}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return false
		}
		key, _ := tok.(string)
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return false
		}
		if !f.member(prefix, key, val) {
			return false
		}
	}
	return true
}

func (f *refFlattener) member(prefix, key string, val json.RawMessage) bool {
	if key == "" {
		return true
	}
	if prefix == "" {
		switch key {
		case "_time", "_msg", "_stream", "_stream_id":
			return true
		case "message":
			return f.text(&f.message, val)
		case "@timestamp":
			return f.text(&f.timestamp, val)
		}
	}
	name := prefix + key
	if len(name) > logdb.MaxFieldName {
		return false
	}
	value := string(val)
	switch val[0] {
	case 'n':
		return true
	case '{':
		return f.object(name+".", val)
	case '"':
		if json.Unmarshal(val, &value) != nil {
			return false
		}
	}
	f.fields[name] = value
	f.size += len(name) + len(value)
	return f.size <= maxECSBytes && len(f.fields)+hubFields <= logdb.MaxFields
}

func (f *refFlattener) text(dst *string, val json.RawMessage) bool {
	if val[0] != '"' || json.Unmarshal(val, dst) != nil {
		return false
	}
	f.size += len(*dst)
	return f.size <= maxECSBytes
}

// sameAsReference compares p with the reference. p may have read other lines before.
func sameAsReference(t *testing.T, p *parser, text string) {
	t.Helper()
	l := line(t0, 0, text)
	want, wantOK := refParse(l)
	got, ok := p.parseECS(l)
	if ok != wantOK || !got.Time.Equal(want.Time) || got.Msg != want.Msg || !maps.Equal(got.Fields, want.Fields) {
		t.Errorf("%.2000q\ngot  %t %v %.500q %.2000q\nwant %t %v %.500q %.2000q", text,
			ok, got.Time, got.Msg, got.Fields, wantOK, want.Time, want.Msg, want.Fields)
	}
}

func corpus() []string {
	var texts []string
	for _, tt := range goldenTexts() {
		texts = append(texts, tt.text)
	}
	for _, tt := range cornerTexts() {
		texts = append(texts, tt.text)
	}
	return texts
}

func TestParseECS_reference(t *testing.T) {
	inserts := []string{" ", "\n", `"`, `\`, ",", ":", "{", "}", "[", "]", "0", "\xff", "\x00", "\u2028", `\ud83d`, "null", "e"}
	p := newParser()
	for n, text := range corpus() {
		sameAsReference(t, p, text)
		if len(text) > 300 {
			continue
		}
		for i := range len(text) + 1 {
			head, tail := text[:i], text[i:]
			sameAsReference(t, p, head)      // cut off
			s := inserts[(n+i)%len(inserts)] // not all everywhere: slow under -race, and FuzzParseECS goes further
			sameAsReference(t, p, head+s+tail)
			if tail != "" {
				sameAsReference(t, p, head+s+tail[1:])
			}
		}
	}
}

func FuzzParseECS(f *testing.F) {
	for _, text := range corpus() {
		f.Add(text)
	}
	p := newParser()
	f.Fuzz(func(t *testing.T, text string) {
		sameAsReference(t, p, text)
		sameAsReference(t, p, ecs(","+text)) // most mutations would lose the message or the timestamp
	})
}

func TestConvert_stream(t *testing.T) {
	for in, want := range map[string]string{"stdout": "stdout", "stderr": "stderr", "": "stdout", "x": "stdout"} {
		l := line(t0, 0, "x")
		l.Stream = in
		if got := Convert("h", batch(container("c", l)), nil).Records[0].Fields["stream"]; got != want {
			t.Errorf("stream %q stored as %q, want %q", in, got, want)
		}
	}
}

// journalOf is a journal source with these lines.
func journalOf(name string, lines ...agentwire.Line) agentwire.ContainerLines {
	for i := range lines {
		lines[i].Stream = agentwire.StreamJournal
	}
	return agentwire.ContainerLines{ID: agentwire.JournalIDPrefix + name, Name: name, Runtime: agentwire.RuntimeJournal,
		Lines: lines}
}

// A journal line's level is the agent's, never the hub's guess; only an ECS line may name its own.
func TestConvert_journal(t *testing.T) {
	const n = 1 << 40
	for _, tt := range []struct{ name, text, level, want, format string }{
		{"logfmt", `time="2026-12-24T10:00:00Z" level=error msg="x"`, "error", "error", "raw"},
		{"no level word", "Started a unit.", "warn", "warn", "raw"},
		{"another spelling", "x", "WARNING", "warn", "raw"},
		{"the agent's wins over the text's", "ERROR x", "info", "info", "raw"},
		{"none", "ERROR x", "", "", "raw"},
		{"unknown", "ERROR x", "loud", "", "raw"},
		{"ECS", ecs(`,"log.level":"error"`), "info", "error", "ecs"},
		{"ECS without a level", ecs(""), "error", "error", "ecs"},
		{"ECS with another logger's level", ecs(`,"level":"warn"`), "WARNING", "warn", "ecs"},
		{"ECS, no level at all", ecs(""), "", "", "ecs"},
		{"ECS with syslog's name", `{"@timestamp":"2026-12-28T10:00:00Z","log.level":"alert","message":"db gone"}`,
			"error", "error", "ecs"},
		{"ECS with syslog's name, none from the agent", ecs(`,"log.level":"alert"`), "", "alert", "ecs"},
		{"ECS with another spelling", ecs(`,"log.level":"WARNING"`), "error", "WARNING", "ecs"},
		{"ECS, unknown level in the last field", ecs(`,"log.level":"alert",` + leaves(0, logdb.MaxFields-hubFields-1)),
			"error", "error", "ecs"},
		{"ECS, no room for one more field", ecs("," + leaves(0, logdb.MaxFields-hubFields)), "error", "", "ecs"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for _, at := range []int{0, n + 3} {
				l := line(t0, at, tt.text)
				l.Level = tt.level
				rec := Convert("h", batch(journalOf("docker.service", l)), nil).Records[0]
				level, has := rec.Fields["log.level"]
				if level != tt.want || has != (tt.want != "") || rec.Fields["format"] != tt.format {
					t.Errorf("n %d: level %q (%v) as %s, want %q as %s", at, level, has, rec.Fields["format"], tt.want, tt.format)
				}
				if rec.Fields["stream"] != "journal" || rec.Fields["container"] != "docker.service" ||
					rec.Fields["container_id"] != "journal:docker.service" {
					t.Errorf("n %d: fields = %v", at, rec.Fields)
				}
			}
		})
	}
}

// Journal[i] stays Records[i]'s with lines dropped in between, and a container's line gets no level from Line.Level.
func TestConvert_journalMarks(t *testing.T) {
	odd := line(t0, 1, "x")
	odd.Level = "error"
	res := Convert("h", batch(container("c", line(t0, 0, "a"), odd),
		journalOf("kernel", line(t0, 8, ""), line(t0, 16, "b"), line(t0, 16, "b")), container("d", line(t0, 0, "c"))), nil)
	if want := []bool{false, false, true, false}; !reflect.DeepEqual(res.Journal, want) || len(res.Records) != len(want) {
		t.Errorf("%d records with journal = %v, want %v", len(res.Records), res.Journal, want)
	}
	if level, has := res.Records[1].Fields["log.level"]; has {
		t.Errorf("a container's line got the level %q", level)
	}
}

func TestConvert_journalCursor(t *testing.T) {
	const n = 1 << 40
	id := agentwire.JournalIDPrefix + "kernel"
	in := batch(journalOf("kernel", line(t0, n, "a"), line(t0, n+1, "b"), line(t0, n+80, "c"), line(t0, n+80, "c")))
	res := Convert("h", in, map[string]agentwire.StreamCursors{id: {Stdout: agentwire.Cursor{TS: t0, N: n}}})
	want := map[string]agentwire.StreamCursors{id: {Stdout: agentwire.Cursor{TS: t0, N: n + 80}}}
	if res.Stored != 2 || res.Duplicate != 2 || !reflect.DeepEqual(res.Cursors, want) {
		t.Errorf("stored %d, %d duplicate, cursors %v; want 2, 2, %v", res.Stored, res.Duplicate, res.Cursors, want)
	}
	if again := Convert("h", in, res.Cursors); again.Stored != 0 || again.Duplicate != 4 {
		t.Errorf("again: stored %d, %d duplicate, want 0 and 4", again.Stored, again.Duplicate)
	}
}

func TestConvert_overlong(t *testing.T) {
	const limit = agentwire.MaxLineBytes
	pad := strings.Repeat("a", limit-1)
	for _, tt := range []struct{ name, text, want string }{
		{"exactly full", pad + "b", pad + "b"},
		{"ASCII", pad + "bcd", pad + "b"},
		{"rune on the limit", pad + "€", pad},
		{"rune before the limit", pad[2:] + "€x", pad[2:] + "€"},
		{"no UTF-8", strings.Repeat("\x80", limit+9), strings.Repeat("\x80", limit)},
		{"ECS", ecs(`,"a":"` + pad + `"`), ecs(`,"a":"` + pad + `"`)[:limit]},
	} {
		rec := Convert("h", batch(container("c", line(t0, 0, tt.text))), nil).Records[0]
		if rec.Msg != tt.want || rec.Fields["format"] != "raw" {
			t.Errorf("%s: %d bytes as %s, want %d raw", tt.name, len(rec.Msg), rec.Fields["format"], len(tt.want))
		}
	}
}

// What the store would drop without an error must not leave Convert.
func TestConvert_fitsTheStore(t *testing.T) {
	esc := strings.Repeat(`\u0001`, 2600) // 6 bytes each again once encoded
	long := strings.Repeat("\x01", agentwire.MaxField)
	c := agentwire.ContainerLines{ID: long, Name: long, Image: long, Lines: []agentwire.Line{
		line(t0, 0, strings.Repeat("\x01", agentwire.MaxLineBytes)),
		line(t0, 1, ecs(`,"a":"`+esc+`"`)),
	}}
	for i, r := range Convert(long, batch(c), nil).Records {
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		if len(raw) > logdb.MaxRecordBytes {
			t.Errorf("record %d: %d bytes encoded, over %d", i, len(raw), logdb.MaxRecordBytes)
		}
	}
	if worst := 6*(maxECSBytes+5*agentwire.MaxField) + 6*logdb.MaxFields + 1024; worst > logdb.MaxRecordBytes {
		t.Errorf("an ECS record may take %d bytes encoded, over %d", worst, logdb.MaxRecordBytes)
	}
}

func TestConvert_cursors(t *testing.T) {
	t1 := t0.Add(time.Nanosecond)
	t2 := t1.Add(time.Nanosecond)
	type cursors = map[string]agentwire.StreamCursors
	stdout := func(ts time.Time, n int) agentwire.StreamCursors {
		return agentwire.StreamCursors{Stdout: agentwire.Cursor{TS: ts, N: n}}
	}
	both := func(out, err time.Time) agentwire.StreamCursors {
		return agentwire.StreamCursors{Stdout: agentwire.Cursor{TS: out}, Stderr: agentwire.Cursor{TS: err}}
	}
	errLine := func(ts time.Time, n int, text string) agentwire.Line {
		return agentwire.Line{TS: ts, N: n, Stream: agentwire.StreamStderr, Text: text}
	}
	tests := []struct {
		name    string
		batch   agentwire.Batch
		cursors cursors
		msgs    []string
		moved   cursors
		dup     int
	}{
		{name: "nothing", batch: batch(), moved: cursors{}},
		{name: "container without lines", batch: batch(container("a")), moved: cursors{}},
		{
			name:  "no cursor yet",
			batch: batch(container("a", line(t0, 0, "x"), line(t0, 1, "y"), line(t1, 0, "z"))),
			msgs:  []string{"x", "y", "z"}, moved: cursors{"a": stdout(t1, 0)},
		},
		{
			name: "stderr behind stdout",
			batch: batch(container("a", line(t1, 0, "x"), line(t2, 0, "y"), errLine(t0, 0, "e"), errLine(t1, 0, "f"),
				errLine(t1, 1, "g"))),
			msgs:  []string{"x", "y", "e", "f", "g"},
			moved: cursors{"a": {Stdout: agentwire.Cursor{TS: t2}, Stderr: agentwire.Cursor{TS: t1, N: 1}}},
		},
		{
			name: "duplicates per stream",
			batch: batch(container("a", line(t1, 0, "x"), errLine(t1, 0, "e"), line(t2, 0, "y"),
				errLine(t0, 0, "f"))),
			cursors: cursors{"a": both(t1, t0)},
			msgs:    []string{"e", "y"}, moved: cursors{"a": both(t2, t1)}, dup: 2,
		},
		{
			name:    "one stream moves, both cursors come back",
			batch:   batch(container("a", errLine(t1, 0, "e")), container("a", line(t2, 0, "x"))),
			cursors: cursors{"a": both(t2, t0)},
			msgs:    []string{"e"}, moved: cursors{"a": both(t2, t1)}, dup: 1,
		},
		{
			name:    "same time, n below, at and above the cursor",
			batch:   batch(container("a", line(t0, 0, "x"), line(t0, 1, "y"), line(t0, 2, "z"))),
			cursors: cursors{"a": stdout(t0, 1)},
			msgs:    []string{"z"}, moved: cursors{"a": stdout(t0, 2)}, dup: 2,
		},
		{
			name:    "all stored before",
			batch:   batch(container("a", line(t0, 0, "x"))),
			cursors: cursors{"a": stdout(t1, 0)}, moved: cursors{}, dup: 1,
		},
		{
			name:  "out of order within a stream",
			batch: batch(container("a", line(t1, 0, "x"), line(t0, 0, "y"))),
			msgs:  []string{"x"}, moved: cursors{"a": stdout(t1, 0)}, dup: 1,
		},
		{
			name:  "empty line moves the cursor only",
			batch: batch(container("a", line(t0, 0, "x"), line(t1, 3, ""))),
			msgs:  []string{"x"}, moved: cursors{"a": stdout(t1, 3)},
		},
		{
			name:    "containers are independent",
			batch:   batch(container("a", line(t0, 0, "x")), container("b", line(t0, 0, "y"))),
			cursors: cursors{"a": stdout(t1, 0)},
			msgs:    []string{"y"}, moved: cursors{"b": stdout(t0, 0)}, dup: 1,
		},
		{
			name: "one container twice",
			batch: batch(container("a", line(t0, 0, "x")), container("b"),
				container("a", line(t0, 0, "x"), line(t1, 0, "y")), container("a", line(t0, 0, "x"))),
			msgs: []string{"x", "y"}, moved: cursors{"a": stdout(t1, 0)}, dup: 2,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := maps.Clone(tt.cursors)
			res := Convert("h", tt.batch, tt.cursors)
			var msgs []string
			for _, r := range res.Records {
				msgs = append(msgs, r.Msg)
			}
			if !reflect.DeepEqual(msgs, tt.msgs) || res.Stored != len(tt.msgs) || res.Duplicate != tt.dup {
				t.Errorf("stored %v (%d), %d duplicate; want %v, %d", msgs, res.Stored, res.Duplicate, tt.msgs, tt.dup)
			}
			if !reflect.DeepEqual(res.Cursors, tt.moved) {
				t.Errorf("cursors = %v, want %v", res.Cursors, tt.moved)
			}
			if !maps.Equal(tt.cursors, before) {
				t.Error("Convert changed the caller's cursors")
			}
			next := maps.Clone(before)
			if next == nil {
				next = cursors{}
			}
			maps.Copy(next, res.Cursors)
			if again := Convert("h", tt.batch, next); again.Stored != 0 || len(again.Cursors) != 0 {
				t.Errorf("the repeated batch stored %d lines, moved %v", again.Stored, again.Cursors)
			}
		})
	}
}

func TestCheck(t *testing.T) {
	long := strings.Repeat("x", agentwire.MaxField+1)
	with := func(change func(*agentwire.ContainerLines)) agentwire.Batch {
		c := container("a", line(t0, 0, "x"))
		change(&c)
		return batch(container("ok"), c)
	}
	at := func(ts time.Time) agentwire.Batch { return batch(container("a", line(ts, 0, "x"))) }
	tests := []struct {
		name  string
		batch agentwire.Batch
		want  string // part of the error, "" = none
	}{
		{"good", with(func(*agentwire.ContainerLines) {}), ""},
		{"empty", batch(), ""},
		{"odd line", batch(container("a", agentwire.Line{TS: t0, Stream: "?", Text: "\xff"})), ""},
		{"longest field", with(func(c *agentwire.ContainerLines) { c.Image = long[1:] }), ""},
		{"schema", agentwire.Batch{Schema: agentwire.LogsSchema + 1}, "schema"},
		{"most containers", batch(manyContainers(agentwire.MaxBatchContainers)...), ""},
		{"containers", batch(manyContainers(agentwire.MaxBatchContainers + 1)...), "containers"},
		{"most lines", batch(container("a", manyLines(agentwire.MaxBatchLines)...)), ""},
		{"lines", batch(container("a", manyLines(agentwire.MaxBatchLines)...), container("b", manyLines(1)...)), "lines"},
		{"no id", with(func(c *agentwire.ContainerLines) { c.ID = "" }), "container 1: no id"},
		{"no name", with(func(c *agentwire.ContainerLines) { c.Name = "" }), "no name"},
		{"long id", with(func(c *agentwire.ContainerLines) { c.ID = long }), "id longer"},
		{"long name", with(func(c *agentwire.ContainerLines) { c.Name = long }), "name longer"},
		{"long image", with(func(c *agentwire.ContainerLines) { c.Image = long }), "image longer"},
		{"long runtime", with(func(c *agentwire.ContainerLines) { c.Runtime = long }), "runtime longer"},
		{"zero time", at(time.Time{}), "time"},
		{"first time", at(minTime), ""},
		{"too early", at(minTime.Add(-1)), "time"},
		{"last time", at(maxTime), ""},
		{"too late", at(maxTime.Add(1)), "time"},
		{"negative n", batch(container("a", line(t0, -1, "x"))), "line 0: negative n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Check(tt.batch)
			if tt.want == "" {
				if err != nil {
					t.Errorf("Check: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want one with %q", err, tt.want)
			}
		})
	}
}

func manyContainers(n int) []agentwire.ContainerLines {
	cs := make([]agentwire.ContainerLines, n)
	for i := range cs {
		cs[i] = container(fmt.Sprint(i))
	}
	return cs
}

func manyLines(n int) []agentwire.Line {
	ls := make([]agentwire.Line, n)
	for i := range ls {
		ls[i] = line(t0, i, "x")
	}
	return ls
}
