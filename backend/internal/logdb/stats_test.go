package logdb

import (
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
	const pipe = ` "pattern":!"" | stats by ("pattern") count() as hits, max(_time) as last`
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
				`{"pattern":"b","hits":"1","last":"2026-12-24T10:00:01Z"}`+"\n"+
					`{"pattern":"a","hits":"5000000000","last":"2026-12-24T10:00:02.123456789Z"}`+"\n")
			tc.f.Start, tc.f.End = from, to
			counts, err := c.PatternCounts(t.Context(), tc.f)
			want := []PatternCount{
				{ID: "a", Count: 5000000000, Last: time.Date(2026, 12, 24, 10, 0, 2, 123456789, time.UTC)},
				{ID: "b", Count: 1, Last: time.Date(2026, 12, 24, 10, 0, 1, 0, time.UTC)},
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
			`* "pattern":in("a") | stats by ("pattern", _time:60000000000ns) count() as hits`},
		"several, odd step": {Filter{Host: "h", Limit: 5}, []string{"a", "", `b")`}, 37500 * time.Millisecond,
			`"host":="h" "pattern":in("a","b\")") | stats by ("pattern", _time:37500000000ns) count() as hits`},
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
	const good = `{"pattern":"a","hits":"1","last":"2026-12-24T10:00:00Z","_time":"2026-12-24T10:00:00Z"}` + "\n"
	for _, line := range []string{
		"oops",
		`{"pattern":"a","hits":"1`,
		`{"hits":"1","last":"2026-12-24T10:00:00Z","_time":"2026-12-24T10:00:00Z"}`,
		`{"pattern":"a","hits":"many","last":"2026-12-24T10:00:00Z","_time":"2026-12-24T10:00:00Z"}`,
		`{"pattern":"a","last":"2026-12-24T10:00:00Z","_time":"2026-12-24T10:00:00Z"}`,
		`{"pattern":"a","hits":"1","last":"soon","_time":"soon"}`,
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
