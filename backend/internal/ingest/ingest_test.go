package ingest

import (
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
		{"ERROR after 3 tries", pattern.Candidate{App: "name-c", Template: "ERROR after <*> tries", Raw: true}},
		// The store would garble it: raw, so neither its app nor its level counts.
		{tooMany, pattern.Candidate{App: "name-c", Template: pattern.Mask(tooMany), Raw: true}},
	}
	var in []agentwire.Line
	var want []pattern.Candidate
	for i, l := range lines {
		in = append(in, line(t0, i, l.text))
		if l.text != "" {
			want = append(want, l.want)
		}
	}
	res := Convert("h", batch(container("c", in...)), nil)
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
		if got := res.Records[0].Fields["container"]; got != name {
			t.Errorf("container = %q, want %q", got, name)
		}
	}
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
	if worst := 6*(maxECSBytes+4*agentwire.MaxField) + 6*logdb.MaxFields + 1024; worst > logdb.MaxRecordBytes {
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
