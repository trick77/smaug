package logdb

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"
)

// statsArgs are the arguments of a stats query over [from, to): no limit among them.
func statsArgs(query string) url.Values {
	return url.Values{"query": {query}, "start": {"2026-12-24T10:00:00Z"}, "end": {"2026-12-24T11:00:00.000000001Z"}}
}

func TestPatternCounts(t *testing.T) {
	const pipe = ` "pattern":!"" | stats by ("pattern") count() as hits, min(_time) as first, max(_time) as last`
	for name, tc := range map[string]struct {
		f    Filter
		want string
	}{
		"all":   {Filter{}, `*` + pipe},
		"limit": {Filter{Limit: 5}, `*` + pipe},
		"conditions": {Filter{App: `a"`, NotPatterns: []string{"b2"}},
			`("service.name":="a\"" or "container":="a\"") !"pattern":in("b2")` + pipe},
	} {
		t.Run(name, func(t *testing.T) {
			c, got := answering(t, "/select/logsql/query",
				`{"pattern":"b","hits":"1","first":"2026-12-24T10:00:01Z","last":"2026-12-24T10:00:01Z"}`+"\n"+
					`{"pattern":"a","hits":"5000000000","first":"2026-12-24T10:00:00.5Z","last":"2026-12-24T10:00:02.123456789Z"}`+"\n")
			tc.f.Start, tc.f.End = from, to
			counts, err := c.PatternCounts(t.Context(), tc.f)
			want := []PatternCount{
				{ID: "a", Count: 5000000000, First: from.Add(500 * time.Millisecond), Last: from.Add(2123456789)},
				{ID: "b", Count: 1, First: from.Add(time.Second), Last: from.Add(time.Second)},
			}
			if err != nil || !reflect.DeepEqual(counts, want) {
				t.Errorf("PatternCounts = %v, %v, want %v", counts, err, want)
			}
			if args := statsArgs(tc.want); !reflect.DeepEqual(*got, args) {
				t.Errorf("arguments =\n%v, want\n%v", *got, args)
			}
		})
	}
}

func TestPatternHits(t *testing.T) {
	for name, tc := range map[string]struct {
		f    Filter
		ids  []string
		step time.Duration
		want string
	}{
		"one": {Filter{}, []string{"a"}, time.Minute,
			`* "pattern":in("a") | stats by ("pattern", _time:60000000000ns offset 0ns) count() as hits`},
		"start within the store's step": {Filter{}, []string{"a"}, 7 * time.Minute,
			`* "pattern":in("a") | stats by ("pattern", _time:420000000000ns offset 120000000000ns) count() as hits`},
		"several, odd step": {Filter{Host: "h", Limit: 5}, []string{"a", "", `b")`}, 37500 * time.Millisecond,
			`"host":="h" "pattern":in("a","b\")") | stats by ("pattern", _time:37500000000ns offset 0ns) count() as hits`},
	} {
		t.Run(name, func(t *testing.T) {
			c, got := answering(t, "/select/logsql/query",
				`{"pattern":"b","_time":"2026-12-24T10:00:00Z","hits":"3"}`+"\n"+
					`{"pattern":"a","_time":"2026-12-24T10:01:00Z","hits":"2"}`+"\n"+
					`{"pattern":"a","_time":"2026-12-24T10:00:22.5Z","hits":"1"}`+"\n")
			tc.f.Start, tc.f.End = from, to
			buckets, err := c.PatternHits(t.Context(), tc.f, tc.ids, tc.step)
			want := []PatternBucket{
				{ID: "a", Time: from.Add(22500 * time.Millisecond), Count: 1},
				{ID: "a", Time: from.Add(time.Minute), Count: 2},
				{ID: "b", Time: from, Count: 3},
			}
			if err != nil || !reflect.DeepEqual(buckets, want) {
				t.Errorf("PatternHits = %v, %v, want %v", buckets, err, want)
			}
			if args := statsArgs(tc.want); !reflect.DeepEqual(*got, args) {
				t.Errorf("arguments =\n%v, want\n%v", *got, args)
			}
		})
	}
}

// The store's steps begin at n*step - offset.
func TestStepOffset(t *testing.T) {
	for _, tc := range []struct {
		start string
		step  time.Duration
		want  time.Duration
	}{
		{"2026-12-24T12:00:00Z", time.Hour, 0},
		{"2026-12-24T12:37:00Z", time.Hour, 23 * time.Minute},
		{"2026-12-24T09:37:00Z", 37500 * time.Millisecond, 30 * time.Second},
		{"2026-12-24T12:59:59.999999999Z", time.Hour, 1},
		{"1969-12-31T23:37:00Z", time.Hour, 23 * time.Minute},
	} {
		start, err := time.Parse(time.RFC3339, tc.start)
		if err != nil {
			t.Fatal(err)
		}
		if got := stepOffset(start, tc.step); got != int64(tc.want) {
			t.Errorf("offset of %s by %s = %s, want %s", tc.start, tc.step, time.Duration(got), tc.want)
		}
	}
	if got := stepOffset(time.Time{}, time.Hour); got != stepOffset(minTime, time.Hour) {
		t.Errorf("offset of the zero time = %s, not that of the first one the store knows", time.Duration(got))
	}
}

func TestStats_timeout(t *testing.T) {
	c, got := answering(t, "/select/logsql/query", "")
	ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
	defer cancel()
	for name, ask := range map[string]func() error{
		"PatternCounts": func() error { _, err := c.PatternCounts(ctx, Filter{}); return err },
		"PatternHits":   func() error { _, err := c.PatternHits(ctx, Filter{}, []string{"a"}, time.Second); return err },
	} {
		if err := ask(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if d, err := time.ParseDuration(got.Get("timeout")); err != nil || d <= 0 || d > time.Hour {
			t.Errorf("%s: timeout = %q, want what the hour has left", name, got.Get("timeout"))
		}
	}
	over, cancelOver := context.WithDeadline(t.Context(), time.Unix(0, 0))
	defer cancelOver()
	if arg := timeoutArg(over); arg != "1ms" { // 0 is the store's default
		t.Errorf("timeout past the deadline = %q, want 1ms", arg)
	}
}

// The store sends no header before a scan has ended.
func TestStats_noHeaderTimeout(t *testing.T) {
	c, _ := answering(t, "/select/logsql/query", "")
	if d := c.statsHC.Transport.(*http.Transport).ResponseHeaderTimeout; d != 0 {
		t.Errorf("stats queries wait %s for the header, want no limit", d)
	}
	if d := c.hc.Transport.(*http.Transport).ResponseHeaderTimeout; d == 0 {
		t.Error("other requests have no header timeout")
	}
	c.hc = nil // would panic if used
	if _, err := c.PatternCounts(t.Context(), Filter{}); err != nil {
		t.Errorf("PatternCounts: %v", err)
	}
	if _, err := c.PatternHits(t.Context(), Filter{}, []string{"a"}, time.Second); err != nil {
		t.Errorf("PatternHits: %v", err)
	}
}

func TestStats_noRequest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("the store was asked")
	}))
	defer srv.Close()
	c := New(srv.URL)
	for _, ids := range [][]string{nil, {}, {""}} {
		if b, err := c.PatternHits(t.Context(), Filter{}, ids, time.Second); b != nil || err != nil {
			t.Errorf("PatternHits of %q = %v, %v, want nothing", ids, b, err)
		}
	}
	for _, step := range []time.Duration{0, -time.Second} {
		if _, err := c.PatternHits(t.Context(), Filter{}, []string{"a"}, step); err == nil {
			t.Errorf("step %s accepted", step)
		}
	}
	bad := Filter{Fields: []FieldFilter{{"lab*", "x"}}}
	if _, err := c.PatternCounts(t.Context(), bad); err == nil {
		t.Error("PatternCounts by a wildcard field accepted")
	}
	if _, err := c.PatternHits(t.Context(), bad, []string{"a"}, time.Second); err == nil {
		t.Error("PatternHits by a wildcard field accepted")
	}
}

func TestStats_refused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, "cannot parse")
	}))
	defer srv.Close()
	c := New(srv.URL)
	if _, err := c.PatternCounts(t.Context(), Filter{}); err == nil || !strings.Contains(err.Error(), "status 400: cannot parse") {
		t.Errorf("PatternCounts: err = %v, want the status", err)
	}
	_, err := c.PatternHits(t.Context(), Filter{}, []string{"a"}, time.Second)
	if err == nil || !strings.Contains(err.Error(), "status 400: cannot parse") {
		t.Errorf("PatternHits: err = %v, want the status", err)
	}
}

func TestStats_garbled(t *testing.T) {
	const good = `{"pattern":"a","hits":"1","first":"2026-12-24T10:00:00Z","last":"2026-12-24T10:00:00Z","_time":"2026-12-24T10:00:00Z"}` + "\n"
	for _, line := range []string{
		"oops",
		`{"pattern":"a","hits":"1`,
		`{"hits":"1","first":"2026-12-24T10:00:00Z","last":"2026-12-24T10:00:00Z","_time":"2026-12-24T10:00:00Z"}`,
		`{"pattern":"a","hits":"many","first":"2026-12-24T10:00:00Z","last":"2026-12-24T10:00:00Z","_time":"2026-12-24T10:00:00Z"}`,
		`{"pattern":"a","first":"2026-12-24T10:00:00Z","last":"2026-12-24T10:00:00Z","_time":"2026-12-24T10:00:00Z"}`,
		`{"pattern":"a","hits":"1","first":"2026-12-24T10:00:00Z","last":"soon","_time":"soon"}`,
		`{"pattern":"a","hits":"1","first":"soon","last":"2026-12-24T10:00:00Z","_time":"soon"}`,
		`{"pattern":"a","hits":"1"}`,
	} {
		c, _ := answering(t, "/select/logsql/query", good+line)
		if got, err := c.PatternCounts(t.Context(), Filter{}); err == nil || got != nil {
			t.Errorf("PatternCounts of %s = %v, %v, want an error", line, got, err)
		}
		if got, err := c.PatternHits(t.Context(), Filter{}, []string{"a"}, time.Second); err == nil || got != nil {
			t.Errorf("PatternHits of %s = %v, %v, want an error", line, got, err)
		}
	}
}
