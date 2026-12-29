package logdb

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

var (
	from = time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	to   = time.Date(2026, 12, 24, 11, 0, 0, 1, time.UTC)
)

// answering is a client of a server that sends body to every request, and the arguments of the last one.
func answering(t *testing.T, path, body string) (*Client, *url.Values) {
	t.Helper()
	got := new(url.Values)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != path || r.URL.RawQuery != "" {
			t.Errorf("request = %s %s, want POST %s and the arguments in the body", r.Method, r.URL, path)
		}
		if err := r.ParseForm(); err != nil {
			t.Errorf("form: %v", err)
		}
		*got = r.PostForm
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return New(srv.URL), got
}

func TestLevel(t *testing.T) {
	for name, want := range map[string]Level{"debug": LevelDebug, "INFO": LevelInfo, "warn": LevelWarn,
		"Warning": LevelWarn, "error": LevelError, "ERR": LevelError, "fatal": LevelError, "critical": LevelError,
		"panic": LevelError, "": LevelNone, "trace": LevelNone, "warn ": LevelNone} {
		if got := LevelOf(name); got != want {
			t.Errorf("LevelOf(%q) = %d, want %d", name, got, want)
		}
	}
	for l, name := range map[Level]string{LevelDebug: "debug", LevelInfo: "info", LevelWarn: "warn", LevelError: "error"} {
		if got := l.String(); got != name {
			t.Errorf("Level(%d) = %q, want %q", l, got, name)
		}
		if got, ok := ParseLevel(name); !ok || got != l {
			t.Errorf("ParseLevel(%q) = %d, %v", name, got, ok)
		}
	}
	for _, l := range []Level{LevelNone, -1, LevelError + 1} {
		if got := l.String(); got != "" {
			t.Errorf("Level(%d) = %q, want none", l, got)
		}
	}
	for _, name := range []string{"", "warning", "INFO", "nope"} {
		if _, ok := ParseLevel(name); ok {
			t.Errorf("ParseLevel(%q) accepted", name)
		}
	}
}

func TestQuery_logsQL(t *testing.T) {
	for name, tc := range map[string]struct {
		f    Filter
		want string
	}{
		"none":      {Filter{}, `*`},
		"term":      {Filter{Terms: []string{"Timeout"}}, `*:i("Timeout")`},
		"two terms": {Filter{Terms: []string{"a", "b"}}, `*:i("a") *:i("b")`},
		"host":      {Filter{Host: "h"}, `"host":="h"`},
		"container": {Filter{Container: "c"}, `("container":="c" or "container_run":="c")`},
		"one-off run": {Filter{Container: "app-run-0a1b2c3d4e5f"},
			`("container":="app-run-0a1b2c3d4e5f" or "container_run":="app-run-0a1b2c3d4e5f")`},
		"hostile container": {Filter{Container: `c") or *`, Host: "h"},
			`"host":="h" ("container":="c\") or *" or "container_run":="c\") or *")`},
		"stream": {Filter{Stream: "stderr"}, `"stream":="stderr"`},
		"app":    {Filter{App: "a"}, `("service.name":="a" or "container":="a")`},
		"app and host": {Filter{App: `a") or *`, Host: "h"},
			`"host":="h" ("service.name":="a\") or *" or "container":="a\") or *")`},
		"own app": {Filter{OwnApp: "a.b"}, `("service.name":="a.b" or ` +
			`"service.name":="" "container":~"^a\\.b(?:(?:-run-|_run_)[0-9a-f]{12})?$")`},
		"own app and host": {Filter{OwnApp: `a") or *`, Host: "h"}, `"host":="h" ("service.name":="a\") or *" or ` +
			`"service.name":="" "container":~"^a\"\\) or \\*(?:(?:-run-|_run_)[0-9a-f]{12})?$")`},
		"debug": {Filter{MinLevel: LevelDebug},
			`"log.level":~"(?i)^(debug|info|warn|warning|error|err|fatal|critical|panic)$"`},
		"warn":  {Filter{MinLevel: LevelWarn}, `"log.level":~"(?i)^(warn|warning|error|err|fatal|critical|panic)$"`},
		"error": {Filter{MinLevel: LevelError}, `"log.level":~"(?i)^(error|err|fatal|critical|panic)$"`},
		"fields": {Filter{Fields: []FieldFilter{{"labels.a", "1"}, {"b c", ""}}},
			`"labels.a":="1" "b c":=""`},
		"all": {Filter{Terms: []string{"x"}, Host: "h", Container: "c", Stream: "stdout", MinLevel: LevelError,
			Fields: []FieldFilter{{"f", "v"}}},
			`*:i("x") "host":="h" ("container":="c" or "container_run":="c") "stream":="stdout" ` +
				`"log.level":~"(?i)^(error|err|fatal|critical|panic)$" "f":="v"`},
		"one of patterns": {Filter{Host: "h", Patterns: []string{"a1", `b")`}, NotPatterns: []string{"c3"}},
			`"host":="h" "pattern":in("a1","b\")") !"pattern":in("c3")`},
		"no patterns out":   {Filter{NotPatterns: []string{}}, `*`},
		"one pattern out":   {Filter{NotPatterns: []string{"a1"}}, `!"pattern":in("a1")`},
		"patterns out":      {Filter{Host: "h", NotPatterns: []string{"a1", "b2"}}, `"host":="h" !"pattern":in("a1","b2")`},
		"hostile pattern":   {Filter{NotPatterns: []string{`a") or *`, "*"}}, `!"pattern":in("a\") or *","*")`},
		"empty pattern":     {Filter{NotPatterns: []string{"", "a1"}}, `!"pattern":in("a1")`},
		"only empty's none": {Filter{NotPatterns: []string{""}}, `*`},
		// Nothing a user types ends its literal.
		"hostile": {Filter{Terms: []string{`") | delete`}, Host: `h" or *`, Fields: []FieldFilter{{`a":*|`, "x\ny\\"}}},
			`*:i("\") | delete") "host":="h\" or *" "a\":*|":="x\ny\\"`},
	} {
		t.Run(name, func(t *testing.T) {
			c, got := answering(t, "/select/logsql/query", "")
			tc.f.Start, tc.f.End, tc.f.Limit = from.In(time.FixedZone("CET", 3600)), to, 7
			recs, err := c.Query(t.Context(), tc.f)
			if err != nil || len(recs) != 0 {
				t.Errorf("Query = %v, %v, want nothing", recs, err)
			}
			want := url.Values{"query": {tc.want}, "limit": {"7"}, "start": {"2026-12-24T10:00:00Z"},
				"end": {"2026-12-24T11:00:00.000000001Z"}}
			if !reflect.DeepEqual(*got, want) {
				t.Errorf("arguments =\n%v, want\n%v", *got, want)
			}
		})
	}
}

// The room is what the query leaves, whatever the ids are split into.
func TestPatternRoom(t *testing.T) {
	const store = 16 << 10
	nasty := strings.Repeat("\x01", 1024) // four bytes each in the query
	for name, tc := range map[string]struct {
		f        Filter
		min, max int
	}{
		"short": {Filter{Host: "web1", MinLevel: LevelDebug}, 800, 850},
		"long":  {Filter{Terms: []string{strings.Repeat("a", 512)}, App: nasty, MinLevel: LevelWarn}, 300, 400},
		"full":  {Filter{Terms: []string{nasty}, App: nasty, Host: nasty}, 0, 0},
	} {
		n := PatternRoom(tc.f)
		if n < tc.min || n > tc.max {
			t.Errorf("%s: room for %d ids, want %d to %d", name, n, tc.min, tc.max)
		}
		for _, in := range []int{0, n / 2, n} {
			f := tc.f
			for i := range n {
				if i < in {
					f.Patterns = append(f.Patterns, anyPattern)
				} else {
					f.NotPatterns = append(f.NotPatterns, anyPattern)
				}
			}
			if size := len(logsQL(f)); n > 0 && (size > maxQuery || size < maxQuery-60 || size > store) {
				t.Errorf("%s: %d ids make %d bytes, want just under %d", name, n, size, maxQuery)
			}
		}
	}
}

func TestFoldCounts(t *testing.T) {
	at := func(m int) time.Time { return from.Add(time.Duration(m) * time.Minute) }
	counts := []PatternCount{{"a", 1, at(3), at(4)}, {"b", 2, at(1), at(2)}, {"g", 4, at(2), at(5)}, {"x", 8, at(0), at(9)}}
	got := FoldCounts(counts, map[string]string{"a": "g", "b": "g", "gone": "h"})
	if want := map[string]PatternCount{"g": {"g", 7, at(1), at(5)}, "x": counts[3]}; !reflect.DeepEqual(got, want) {
		t.Errorf("FoldCounts = %v, want %v", got, want)
	}
	if got := FoldCounts(counts, nil); len(got) != len(counts) || got["a"] != counts[0] {
		t.Errorf("without groups = %v", got)
	}
}

func TestQuote(t *testing.T) {
	for in, want := range map[string]string{
		`a"b`: `"a\"b"`, `a\`: `"a\\"`, "a\nb": `"a\nb"`, "a|b": `"a|b"`, "*": `"*"`, ")": `")"`, "ä": `"ä"`,
		"\x00\xff": `"\x00\xff"`, "": `""`,
	} {
		got := quote(in)
		if got != want {
			t.Errorf("quote(%q) = %s, want %s", in, got, want)
		}
		if back, err := strconv.Unquote(got); err != nil || back != in {
			t.Errorf("quote(%q) reads back as %q, %v", in, back, err)
		}
	}
}

func TestQuery_records(t *testing.T) {
	c, _ := answering(t, "/select/logsql/query",
		`{"_time":"2026-12-24T10:00:01Z","_msg":"old","_stream":"{host=\"h\"}","_stream_id":"1","host":"h"}`+"\n"+
			`{"_time":"2026-12-24T10:00:02.123456789Z","_msg":"new, first","log.level":"info"}`+"\n"+
			`{"_time":"2026-12-24T10:00:02.123456789Z","_msg":"new, second"}`+"\n"+
			`{"_time":"2026-12-24T10:00:02.123456788Z","_msg":"1 ns older"}`+"\n")
	newest := time.Date(2026, 12, 24, 10, 0, 2, 123456789, time.UTC)
	want := []Record{
		{Time: newest, Msg: "new, first", Fields: map[string]string{"log.level": "info"}},
		{Time: newest, Msg: "new, second", Fields: map[string]string{}},
		{Time: newest.Add(-1), Msg: "1 ns older", Fields: map[string]string{}},
		{Time: time.Date(2026, 12, 24, 10, 0, 1, 0, time.UTC), Msg: "old", Fields: map[string]string{"host": "h"}},
	}
	for _, limit := range []int{10, 2} { // a server that sends more than asked for
		got, err := c.Query(t.Context(), Filter{Start: from, End: to, Limit: limit})
		if err != nil || !reflect.DeepEqual(got, want[:min(limit, len(want))]) {
			t.Errorf("limit %d: %v, %v, want %v", limit, got, err, want)
		}
	}
}

func TestQuery_refusesFilter(t *testing.T) {
	c := New("http://192.0.2.1") // never asked
	if _, err := c.Query(t.Context(), Filter{}); err == nil {
		t.Error("a query without a limit was sent")
	}
	for _, name := range []string{"", "_time", "_stream", "_stream_id", "*", "lab*"} {
		if _, err := c.Query(t.Context(), Filter{Limit: 1, Fields: []FieldFilter{{name, "x"}}}); err == nil {
			t.Errorf("a filter by %q was sent", name)
		}
	}
	for _, name := range []string{"_msg", "labels.a", "a*b"} {
		if !Filterable(name) {
			t.Errorf("%q is not filterable", name)
		}
	}
}

// A bound outside the unix-nanosecond range makes the store answer nothing at all.
func TestQuery_clampsRange(t *testing.T) {
	c, got := answering(t, "/select/logsql/query", "")
	if _, err := c.Query(t.Context(), Filter{End: time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC), Limit: 1}); err != nil {
		t.Fatal(err)
	}
	if s, e := got.Get("start"), got.Get("end"); s != "1677-09-21T00:12:43.145224192Z" || e != "2262-04-11T23:47:16.854775807Z" {
		t.Errorf("range = %s to %s", s, e)
	}
}

func TestStreamValues(t *testing.T) {
	c, got := answering(t, "/select/logsql/stream_field_values",
		`{"values":[{"value":"web2","hits":9},{"value":"db","hits":3},{"value":"web1","hits":1}]}`)
	values, err := c.StreamValues(t.Context(), "host", from, to)
	if err != nil || !reflect.DeepEqual(values, []string{"db", "web1", "web2"}) {
		t.Errorf("StreamValues = %v, %v", values, err)
	}
	want := url.Values{"query": {"*"}, "field": {"host"}, "limit": {"1000"}, "start": {"2026-12-24T10:00:00Z"},
		"end": {"2026-12-24T11:00:00.000000001Z"}}
	if !reflect.DeepEqual(*got, want) {
		t.Errorf("arguments =\n%v, want\n%v", *got, want)
	}
}

func TestFieldValues(t *testing.T) {
	c, got := answering(t, "/select/logsql/field_values",
		`{"values":[{"value":"","hits":9},{"value":"trakk","hits":3},{"value":"flow","hits":1}]}`)
	values, err := c.FieldValues(t.Context(), AppField, from, to)
	if err != nil || !reflect.DeepEqual(values, []string{"flow", "trakk"}) {
		t.Errorf("FieldValues = %v, %v", values, err)
	}
	if f := got.Get("field"); f != "service.name" {
		t.Errorf("field = %q", f)
	}
}

// reads are the client's reading calls, which fail alike.
var reads = map[string]func(context.Context, *Client) error{
	"Query": func(ctx context.Context, c *Client) error {
		_, err := c.Query(ctx, Filter{Start: from, End: to, Limit: 1, Terms: []string{"s3cret"}})
		return err
	},
	"StreamValues": func(ctx context.Context, c *Client) error {
		_, err := c.StreamValues(ctx, "host", from, to)
		return err
	},
}

func TestRead_refused(t *testing.T) {
	for name, read := range reads {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, "cannot parse"+strings.Repeat("x", 2000))
		}))
		c := New(srv.URL)
		err := read(t.Context(), c)
		if err == nil || !strings.Contains(err.Error(), "status 400: cannot parsexxx") || len(err.Error()) > 600 {
			t.Errorf("%s: err = %v, want the status and the body's start", name, err)
		}
		srv.Close()
		if err := read(t.Context(), c); err == nil || strings.Contains(err.Error(), "s3cret") {
			t.Errorf("%s from a stopped server: err = %v, want one without the query", name, err)
		}
		if err := read(t.Context(), New("http://bad host")); err == nil {
			t.Errorf("%s from a malformed URL succeeded", name)
		}
	}
}

func TestRead_garbled(t *testing.T) {
	for _, body := range []string{"oops", `{"_time":"2026-12-24T10:00:01Z","_msg":"cut o`, `{"_msg":"no time"}`} {
		c, _ := answering(t, "/select/logsql/query", body)
		if recs, err := c.Query(t.Context(), Filter{Start: from, End: to, Limit: 1}); err == nil {
			t.Errorf("%s: %v, want an error", body, recs)
		}
	}
	c, _ := answering(t, "/select/logsql/stream_field_values", "oops")
	if v, err := c.StreamValues(t.Context(), "host", from, to); err == nil {
		t.Errorf("StreamValues = %v, want an error", v)
	}
}

func TestRead_cancel(t *testing.T) {
	for name, read := range reads {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			release := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				cancel() // the request has arrived, the answer never does
				<-release
			}))
			defer srv.Close()
			defer close(release)
			if err := read(ctx, New(srv.URL)); !errors.Is(err, context.Canceled) {
				t.Errorf("err = %v, want context.Canceled", err)
			}
		})
	}
}

func TestQuery_oversize(t *testing.T) {
	line := `{"_time":"2026-12-24T10:00:01Z","_msg":"` + strings.Repeat("x", 4<<20) + `"}` + "\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		for range maxResponse/len(line) + 1 {
			if _, err := io.WriteString(w, line); err != nil {
				return
			}
		}
	}))
	defer srv.Close()
	_, err := New(srv.URL).Query(t.Context(), Filter{Start: from, End: to, Limit: 1})
	if err == nil || !strings.Contains(err.Error(), "longer than") {
		t.Errorf("err = %v, want the answer refused as too long", err)
	}
}
