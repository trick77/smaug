package ingest

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/trick77/smaug/internal/agentwire"
	"github.com/trick77/smaug/internal/logdb"
)

// goldenLong is the string length from which the golden holds a string's ends, size and hash only.
const goldenLong = 600

type goldenText struct{ name, text string }

// stamp is ecs without a message: extra members after the timestamp.
func stamp(extra string) string { return `{"@timestamp":"2026-12-24T10:00:00Z"` + extra + `}` }

// leaves is n members "<from>":1, "<from+1>":1, ….
func leaves(from, n int) string {
	s := make([]string, n)
	for i := range s {
		s[i] = fmt.Sprintf(`"%04d":1`, from+i)
	}
	return strings.Join(s, ",")
}

// sized is an ECS line that takes exactly size bytes of maxECSBytes, of which spent are taken by what extra adds.
func sized(size, spent int, extra string) string {
	const parent, n = 100, 300
	const taken = len("2026-12-24T10:00:00Z") + len("m") + n*(parent+len(".0000")+len("1")) + len("fill")
	return ecs(`,"` + strings.Repeat("p", parent) + `":{` + leaves(0, n) + `},"fill":"` +
		strings.Repeat("x", size-spent-taken) + `"` + extra)
}

func goldenTexts() []goldenText {
	const fields = logdb.MaxFields - hubFields
	name := func(n int) string { return strings.Repeat("k", n) }
	at := func(ts string) string { return `{"@timestamp":"` + ts + `","message":"m"}` }
	pad := strings.Repeat("a", agentwire.MaxLineBytes)
	return []goldenText{
		{"plain", `{"@timestamp":"2026-12-24T10:00:00.123456Z","log.level":"info","message":"started","ecs.version":"1.6.0",` +
			`"service.name":"smaug","labels":{"addr":":8080","n":3}}`},
		{"nested", ecs(`,"labels":{"a":{"b":{"c":"deep"},"d":"1"},"e":"2"},"z":"3"`)},
		{"nested reserved names", ecs(`,"o":{"message":"x","@timestamp":"y","_time":"z","_msg":"1","_stream":"2"}`)},
		{"dotted key before the nested one", ecs(`,"a.b":"dotted","a":{"b":"nested"}`)},
		{"dotted key after the nested one", ecs(`,"a":{"b":"nested"},"a.b":"dotted"`)},
		{"dotted key nested", ecs(`,"a":{"b.c":"1","b":{"c":"2"}},"a.b":{"c":"3"}`)},
		{"value and object of one name", ecs(`,"a":"1","a":{"b":"2"},"a":"3"`)},
		{"duplicate keys", ecs(`,"a":"1","a":"2","o":{"b":"1","b":"2"},"o":{"b":"3","c":"4"}`)},
		{"duplicate message and timestamp", ecs(`,"message":"last","@timestamp":"2026-12-24T11:00:00Z"`)},
		{"duplicate then null", ecs(`,"a":"1","a":null`)},
		{"message replaced by an empty one", ecs(`,"message":""`)},
		{"message replaced by null", ecs(`,"message":null`)},
		{"empty message replaced", stamp(`,"message":"","message":"m"`)},
		{"escaped values", ecs(`,"a":"\n\r\t\b\f\"\\\/","b":"\u00e9 \u00E9 \u0000 \u001b[0m","c":"\ud83d\ude00","d":"<&>\u2028"`)},
		{"lone surrogates", ecs(`,"a":"\ud800","b":"\ud800x","c":"\udc00\ud800","d":"\ud800\u0041","e":"\ud800\ud83d\ude00"`)},
		{"escaped keys", ecs(`,"a\nb":"1","a\"b":"2","\u00e9":"3","é":"4","\ud83d\ude00":"5","\ud800":"6","a\u002eb":"7","a":{"b":"8"}`)},
		{"escaped names of its own", `{"\u0040timestamp":"2026-12-24T10:00:00Z","m\u0065ssage":"m","\u005ftime":"x"}`},
		{"escaped message", stamp(`,"message":"a\n\"b\" \u00e9\ud83d\ude00\ud800"`)},
		{"escaped timestamp", `{"@timestamp":"2026-12-24T10\u003a00:00Z","message":"m"}`},
		{"numbers", ecs(`,"a":1,"b":1.0,"c":1e3,"d":-0,"e":1E+2,"f":12345678901234567890123,"g":-1.50e-07,"h":0,"i":1e999`)},
		{"literals", ecs(`,"a":true,"b":false,"c":null,"o":{"a":true,"b":null}`)},
		{"message in null", stamp(`,"message":null`)},
		{"timestamp null", `{"@timestamp":null,"message":"m"}`},
		{"arrays", ecs(`,"a":[1,"x",true,null],"b":[{"c":1},{"c":{"d":2}}],"c":[],"d":[ 1 ,  "x"	, [ ] ],"e":["\u00e9\/","<"]`)},
		{"empty objects", ecs(`,"a":{},"b":{ },"c":{"d":{}}`)},
		{"empty strings", ecs(`,"a":"","b":{"c":""}`)},
		{"white space", " \t{ \"@timestamp\" :\t\"2026-12-24T10:00:00Z\" ,\r\n\"message\" : \"m\" , \"a\" : 1 , \"o\" : { \"b\" : \"2\" } }\r\n "},
		{"reserved keys", ecs(`,"_time":"x","_msg":"x","_stream":{"a":"x"},"_stream_id":1,"_stream.a":"kept","":"x","":{"a":1}`)},
		{"empty key nested", ecs(`,"o":{"":"x","a":"1"},"o.":"2","p":{".":"3"}`)},
		{"the hub's fields", ecs(`,"host":"x","container":"x","container_id":"x","image":"x","stream":"x","format":"x","host.name":"kept"`)},

		{"no message", stamp(`,"msg":"m"`)}, {"empty message", stamp(`,"message":""`)}, {"message a number", stamp(`,"message":1`)},
		{"message an object", stamp(`,"message":{"a":"b"}`)}, {"message an array", stamp(`,"message":["m"]`)},
		{"message in another case", stamp(`,"Message":"m"`)}, {"message a number, then a string", stamp(`,"message":1,"message":"m"`)},
		{"no timestamp", `{"message":"m"}`}, {"timestamp a number", `{"@timestamp":1798106400,"message":"m"}`},
		{"timestamp empty", at("")}, {"timestamp with nanoseconds", at("2026-12-24T10:00:00.123456789Z")},
		{"timestamp below nanoseconds", at("2026-12-24T10:00:00.1234567899Z")}, {"timestamp with a comma", at("2026-12-24T10:00:00,5Z")},
		{"timestamp with an offset", at("2026-12-24T12:00:00.5+02:00")}, {"timestamp with a wide offset", at("2026-12-24T10:00:00+24:00")},
		{"timestamp with a space", at("2026-12-24 10:00:00Z")}, {"timestamp in lower case", at("2026-12-24t10:00:00z")},
		{"timestamp without a zone", at("2026-12-24T10:00:00")}, {"timestamp in a short hour", at("2026-12-24T9:00:00Z")},
		{"timestamp of no day", at("2026-02-30T10:00:00Z")}, {"timestamp in a leap second", at("2026-12-24T10:00:60Z")},
		{"timestamp a day early", at("2026-12-23T10:00:01.000000005Z")}, {"timestamp over a day early", at("2026-12-23T10:00:01.000000004Z")},
		{"timestamp a day late", at("2026-12-25T10:00:01.000000005Z")}, {"timestamp over a day late", at("2026-12-25T10:00:01.000000006Z")},
		{"timestamp of year 1", at("0001-01-01T00:00:00Z")},

		{"invalid UTF-8 in a value", ecs(",\"a\":\"x\xffy\",\"b\":\"\xe2\x82\",\"c\":\"\\n\xff\"")},
		{"invalid UTF-8 in a key", ecs(",\"x\xffy\":\"1\",\"o\":{\"\xe2\x82\":\"2\"}")},
		{"invalid UTF-8 in the message", stamp(",\"message\":\"x\xffy\"")},
		{"invalid UTF-8 in an array", ecs(",\"a\":[\"x\xffy\"]")},
		{"invalid UTF-8 outside a string", ecs(",\"a\":1\xff")},

		{"text behind the object", ecs("") + " x"}, {"object behind the object", ecs("") + ecs("")},
		{"unclosed", ecs("")[:len(ecs(""))-1]}, {"trailing comma", ecs(",")}, {"no colon", ecs(`,"a" 1`)}, {"leading zero", ecs(`,"a":01`)},
		{"unquoted", ecs(`,a:1`)}, {"control character in a string", ecs(",\"a\":\"x\ty\"")}, {"bad escape", ecs(`,"a":"\x"`)},
		{"broken after a limit", ecs(`,"` + name(logdb.MaxFieldName+1) + `":1,`)}, {"NaN", ecs(`,"a":NaN`)},
		{"array", "[" + ecs("") + "]"}, {"scalar", `"m"`}, {"empty object", "{}"}, {"byte order mark", "\ufeff" + ecs("")},
		{"vertical tab before the object", "\v" + ecs("")},

		{"longest name", ecs(`,"` + name(logdb.MaxFieldName) + `":1`)}, {"name too long", ecs(`,"` + name(logdb.MaxFieldName+1) + `":1`)},
		{"longest name nested", ecs(`,"` + name(logdb.MaxFieldName-2) + `":{"a":1}`)},
		{"name too long nested", ecs(`,"` + name(logdb.MaxFieldName-1) + `":{"a":1}`)},
		{"longest name in bytes", ecs(`,"` + strings.Repeat("é", logdb.MaxFieldName/2) + `":1`)},
		{"name too long in bytes", ecs(`,"` + strings.Repeat("é", logdb.MaxFieldName/2) + `k":1`)},
		{"longest name written longer", ecs(`,"` + strings.Repeat(`\u006b`, logdb.MaxFieldName) + `":1`)},
		{"name too long for null", ecs(`,"` + name(logdb.MaxFieldName+1) + `":null`)},
		{"name too long for an empty object", ecs(`,"` + name(logdb.MaxFieldName+1) + `":{}`)},
		{"full size", sized(maxECSBytes, 0, "")}, {"over size", sized(maxECSBytes+1, 0, "")},
		{"full size with a replaced value", sized(maxECSBytes, 7, `,"a":"12","a":"345"`)},
		{"over size with a replaced value", sized(maxECSBytes+1, 7, `,"a":"12","a":"345"`)},
		{"full size with a replaced message", sized(maxECSBytes, 3, `,"message":"abc"`)},
		{"over size with a replaced message", sized(maxECSBytes+1, 3, `,"message":"abc"`)},
		{"full size with null", sized(maxECSBytes, 0, `,"null":null,"o":{},"":"x","_msg":"x"`)},
		{"full size with escapes", sized(maxECSBytes, 5, `,"a":"\u00e9\n\""`)},
		{"most fields", ecs("," + leaves(0, fields))}, {"too many fields", ecs("," + leaves(0, fields+1))},
		{"most fields, one twice", ecs("," + leaves(0, fields) + "," + leaves(0, 1))},
		{"most fields with null", ecs("," + leaves(0, fields) + `,"null":null,"o":{},"":"x","_msg":"x"`)},
		{"nested as deep as a name goes", ecs(`,` + strings.Repeat(`"a":{`, 63) + `"ab":1` + strings.Repeat("}", 63))},
		{"nested deeper", ecs(`,` + strings.Repeat(`"a":{`, 64) + `"ab":1` + strings.Repeat("}", 64))},
		{"arrays nested deep", ecs(`,"a":` + strings.Repeat("[", 5000) + strings.Repeat("]", 5000))},

		{"text", "plain <text> \"quoted\" \x1b[31mred\x1b[0m"}, {"blank", "  \t"}, {"empty", ""}, {"no UTF-8", "\xff\xfe a\xc3"},
		{"text exactly full", pad}, {"text over the limit", pad + "b"}, {"rune at the limit", pad[1:] + "€"},
		{"rune before the limit", pad[3:] + "€x"}, {"no UTF-8 over the limit", strings.Repeat("\x80", agentwire.MaxLineBytes+1)},
		{"ECS exactly full", ecs(`,"a":"` + pad[len(ecs(`,"a":""`)):] + `"`)},
		{"ECS over the limit", ecs(`,"a":"` + pad[len(ecs(`,"a":""`)):] + `b"`)},
	}
}

// goldenString is how the golden holds a string. JSON knows no invalid UTF-8, such a string is there as Go writes it.
func goldenString(s string) any {
	if len(s) >= goldenLong {
		return map[string]string{"bytes": strconv.Itoa(len(s)), "head": strconv.Quote(s[:20]), "tail": strconv.Quote(s[len(s)-20:]),
			"sha256": fmt.Sprintf("%x", sha256.Sum256([]byte(s)))}
	}
	if !utf8.ValidString(s) {
		return map[string]string{"go": strconv.Quote(s)}
	}
	return s
}

func goldenJSON(t *testing.T, v any) string {
	t.Helper()
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// goldenRecord is how the golden holds a record. Of hundreds of fields it keeps the number and a hash.
func goldenRecord(t *testing.T, r logdb.Record) string {
	t.Helper()
	fields := make(map[string]any, len(r.Fields))
	for k, v := range r.Fields {
		if !utf8.ValidString(k) {
			k = "go:" + strconv.Quote(k)
		}
		fields[k] = goldenString(v)
	}
	var out any = fields // encoded sorted by key
	if len(fields) > 100 {
		out = map[string]string{"fields": strconv.Itoa(len(fields)),
			"sha256": fmt.Sprintf("%x", sha256.Sum256([]byte(goldenJSON(t, fields))))}
	}
	return goldenJSON(t, struct {
		Time   string `json:"time"`
		Msg    any    `json:"msg"`
		Fields any    `json:"fields"`
	}{r.Time.UTC().Format(time.RFC3339Nano), goldenString(r.Msg), out})
}

func goldenSummary(t *testing.T, res Result) string {
	t.Helper()
	return goldenJSON(t, struct {
		Stored    int                                `json:"stored"`
		Duplicate int                                `json:"duplicate"`
		Cursors   map[string]agentwire.StreamCursors `json:"cursors"`
	}{res.Stored, res.Duplicate, res.Cursors})
}

func TestGolden_convert(t *testing.T) {
	var all strings.Builder
	var lines []agentwire.Line
	var single []logdb.Record
	for i, tt := range goldenTexts() {
		l := line(t0, i, tt.text)
		lines = append(lines, l)
		res := Convert("web1", batch(container("c1", l)), nil)
		single = append(single, res.Records...)
		fmt.Fprintf(&all, "# %s\n", tt.name)
		for _, r := range res.Records {
			all.WriteString(goldenRecord(t, r))
		}
	}

	// A line's record does not depend on the lines around it.
	res := Convert("web1", batch(container("c1", lines...)), nil)
	if len(res.Records) != len(single) {
		t.Fatalf("one batch gives %d records, one by one %d", len(res.Records), len(single))
	}
	for i, r := range res.Records {
		if !r.Time.Equal(single[i].Time) || r.Msg != single[i].Msg || !reflect.DeepEqual(r.Fields, single[i].Fields) {
			t.Errorf("record %d in one batch is\n%swant\n%s", i, goldenRecord(t, r), goldenRecord(t, single[i]))
		}
	}
	all.WriteString("# all in one batch\n" + goldenSummary(t, res))

	on := func(stream string, ns, n int, text string) agentwire.Line {
		return agentwire.Line{TS: t0.Add(time.Duration(ns)), N: n, Stream: stream, Text: text}
	}
	const out, errOut = agentwire.StreamStdout, agentwire.StreamStderr
	res = Convert("web1", batch(
		container("c1", on(out, 0, 3, "at the cursor"), on(out, 0, 4, "above it"), on(errOut, 0, 0, "behind stdout"),
			on(out, 0, 2, "below"), on(errOut, 0, 1, ecs(`,"stream":"x"`)), on(out, 1, 0, ""), on(errOut, 0, 1, "twice"), on("", 2, 0, "no stream")),
		container("c2", on(errOut, 5, 0, "not above its cursor")),
		container("c3"),
		container("c1", on(out, 2, 0, "again"), on(errOut, 1, 0, "the same container later")),
		container("c4", on(errOut, 7, 2, "new")),
	), map[string]agentwire.StreamCursors{
		"c1": {Stdout: agentwire.Cursor{TS: t0, N: 3}},
		"c2": {Stdout: agentwire.Cursor{TS: t0}, Stderr: agentwire.Cursor{TS: t0.Add(5)}},
		"c9": {Stdout: agentwire.Cursor{TS: t0}},
	})
	all.WriteString("# both streams above and below the cursors\n")
	for _, r := range res.Records {
		all.WriteString(goldenRecord(t, r))
	}
	all.WriteString(goldenSummary(t, res))
	compareGolden(t, "convert.golden", all.String())
}

// compareGolden compares got with testdata/file line by line; GOLDEN_UPDATE=1 writes the file instead.
func compareGolden(t *testing.T, file, got string) {
	t.Helper()
	path := filepath.Join("testdata", file)
	if os.Getenv("GOLDEN_UPDATE") == "1" {
		if err := os.MkdirAll("testdata", 0o750); err != nil {
			t.Fatal(err)
		}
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
