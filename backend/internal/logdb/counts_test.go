package logdb

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"
)

// The range of the answers below, which VictoriaLogs v1.56 gave to the queries the tests expect.
var (
	statsStart = time.Date(2026, 12, 26, 10, 0, 3, 0, time.UTC)
	statsEnd   = statsStart.Add(5 * time.Minute)
)

const (
	queryPath = "/select/logsql/query"

	levelAnswer = `{"n":"1","log.level":"ERROR","steps":"[{\"first\":\"2026-12-26T10:00:03.000000001Z\",\"last\":\"2026-12-26T10:00:03.000000001Z\",\"n\":\"1\"}]"}
{"n":"1","log.level":"warn","steps":"[{\"first\":\"2026-12-26T10:02:04Z\",\"last\":\"2026-12-26T10:02:04Z\",\"n\":\"1\"}]"}
{"n":"1","log.level":"warning","steps":"[{\"first\":\"2026-12-26T10:02:03.5Z\",\"last\":\"2026-12-26T10:02:03.5Z\",\"n\":\"1\"}]"}
{"n":"1","log.level":"info","steps":"[{\"first\":\"2026-12-26T10:03:00Z\",\"last\":\"2026-12-26T10:03:00Z\",\"n\":\"1\"}]"}
{"n":"1","log.level":"error","steps":"[{\"first\":\"2026-12-26T10:00:07Z\",\"last\":\"2026-12-26T10:00:07Z\",\"n\":\"1\"}]"}
{"n":"2","steps":"[{\"first\":\"2026-12-26T10:04:59.999999999Z\",\"last\":\"2026-12-26T10:05:00Z\",\"n\":\"2\"}]"}
`
	appAnswer = `{"n":"2","service.name":"postgres","host":"web1","steps":"[{\"first\":\"2026-12-26T10:04:59.999999999Z\",\"last\":\"2026-12-26T10:05:00Z\",\"n\":\"2\"}]"}
{"n":"1","service.name":"flow","host":"web2","log.level":"error","steps":"[{\"first\":\"2026-12-26T10:00:07Z\",\"last\":\"2026-12-26T10:00:07Z\",\"n\":\"1\"}]"}
{"n":"1","service.name":"flow","host":"web1","log.level":"ERROR","steps":"[{\"first\":\"2026-12-26T10:00:03.000000001Z\",\"last\":\"2026-12-26T10:00:03.000000001Z\",\"n\":\"1\"}]"}
{"n":"1","service.name":"flow","host":"web1","log.level":"info","steps":"[{\"first\":\"2026-12-26T10:03:00Z\",\"last\":\"2026-12-26T10:03:00Z\",\"n\":\"1\"}]"}
{"n":"1","service.name":"flow","host":"web1","log.level":"warning","steps":"[{\"first\":\"2026-12-26T10:02:03.5Z\",\"last\":\"2026-12-26T10:02:03.5Z\",\"n\":\"1\"}]"}
`
	messageAnswer = `{"n":"1","service.name":"flow","log.level":"error","_msg":"job \u003cn> failed","steps":"[{\"first\":\"2026-12-26T10:00:07Z\",\"last\":\"2026-12-26T10:00:07Z\",\"n\":\"1\"}]"}
{"n":"1","service.name":"flow","log.level":"ERROR","_msg":"job \u003cn> failed","steps":"[{\"first\":\"2026-12-26T10:00:03.000000001Z\",\"last\":\"2026-12-26T10:00:03.000000001Z\",\"n\":\"1\"}]"}
{"n":"1","service.name":"flow","log.level":"warning","_msg":"dial tcp \u003cip>:\u003cn>: connection refused","steps":"[{\"first\":\"2026-12-26T10:02:03.5Z\",\"last\":\"2026-12-26T10:02:03.5Z\",\"n\":\"1\"}]"}
`
)

// statsBuckets are the minutes of the range with counts by step.
func statsBuckets(counts map[int]LevelCounts) []Bucket {
	buckets := make([]Bucket, 5)
	for i := range buckets {
		buckets[i] = Bucket{Time: statsStart.Add(time.Duration(i) * time.Minute), Counts: counts[i]}
	}
	return buckets
}

// countArgs are the arguments of a counting query over the range in minutes: cond, pipes, then by fields.
func countArgs(cond, pipes, by string) url.Values {
	return url.Values{"start": {"2026-12-26T10:00:03Z"}, "end": {"2026-12-26T10:05:03Z"}, "query": {cond + " " + pipes +
		" | stats by (_time:60000000000ns offset 57000000000ns, " + by + ") count() n, min(_time) first, max(_time) last" +
		" | stats by (" + by + ") sum(n) n, json_values(n, first, last) steps | sort by (n desc) limit 5001"}}
}

func TestHistogram(t *testing.T) {
	c, got := answering(t, queryPath, levelAnswer)
	f := Filter{Start: statsStart, End: statsEnd, Host: `h" or *`, Terms: []string{"x"}, Limit: 7}
	buckets, err := c.Histogram(t.Context(), f, time.Minute)
	want := statsBuckets(map[int]LevelCounts{0: {LevelError: 2}, 2: {LevelInfo: 1, LevelWarn: 2}, 4: {LevelNone: 2}})
	if err != nil || !reflect.DeepEqual(buckets, want) {
		t.Errorf("Histogram = %v, %v, want %v", buckets, err, want)
	}
	if args := countArgs(`*:i("x") "host":="h\" or *"`, "", `"log.level"`); !reflect.DeepEqual(*got, args) {
		t.Errorf("arguments =\n%v, want\n%v", *got, args)
	}
}

func TestHistogram_steps(t *testing.T) {
	c, got := answering(t, queryPath, "")
	for name, tc := range map[string]struct {
		start, end time.Time
		step       time.Duration
		n          int
		offset     string
	}{
		"exact":        {statsStart, statsStart.Add(time.Minute), 30 * time.Second, 2, "27000000000ns"},
		"rest":         {statsStart, statsStart.Add(time.Minute + 1), 30 * time.Second, 3, "27000000000ns"},
		"short":        {statsStart, statsStart.Add(1), time.Second, 1, "0ns"},
		"before epoch": {time.Unix(-7, 0), time.Unix(3, 0), 5 * time.Second, 2, "2000000000ns"},
	} {
		buckets, err := c.Histogram(t.Context(), Filter{Start: tc.start, End: tc.end}, tc.step)
		if err != nil || len(buckets) != tc.n {
			t.Errorf("%s: %d buckets, %v, want %d", name, len(buckets), err, tc.n)
			continue
		}
		for i, b := range buckets {
			if b.Counts != (LevelCounts{}) || !b.Time.Equal(tc.start.Add(time.Duration(i)*tc.step)) {
				t.Errorf("%s: bucket %d = %v", name, i, b)
			}
		}
		if q := got.Get("query"); !strings.Contains(q, " offset "+tc.offset+",") {
			t.Errorf("%s: query = %s, want offset %s", name, q, tc.offset)
		}
	}
}

func TestAppStats(t *testing.T) {
	c, got := answering(t, queryPath, appAnswer)
	apps, err := c.AppStats(t.Context(), statsStart, statsEnd, time.Minute)
	want := []AppStat{
		{App: "postgres", Hosts: []string{"web1"}, Buckets: statsBuckets(map[int]LevelCounts{4: {LevelNone: 2}})},
		{App: "flow", Hosts: []string{"web1", "web2"}, LastError: time.Date(2026, 12, 26, 10, 0, 7, 0, time.UTC),
			Buckets: statsBuckets(map[int]LevelCounts{0: {LevelError: 2}, 2: {LevelInfo: 1, LevelWarn: 1}})},
	}
	if err != nil || !reflect.DeepEqual(apps, want) {
		t.Errorf("AppStats = %+v, %v, want %+v", apps, err, want)
	}
	args := countArgs(`*`, ` | format if ("service.name":="") "<container>" as "service.name"`,
		`"service.name", "host", "log.level"`)
	if !reflect.DeepEqual(*got, args) {
		t.Errorf("arguments =\n%v, want\n%v", *got, args)
	}
}

func TestMessages(t *testing.T) {
	c, got := answering(t, queryPath, messageAnswer)
	msgs, truncated, err := c.Messages(t.Context(), statsStart, statsEnd, `a") or *`, time.Minute)
	refused := time.Date(2026, 12, 26, 10, 2, 3, 5e8, time.UTC)
	want := []MessageStat{
		{App: "flow", Level: LevelError, Pattern: "job <n> failed", Count: 2, First: statsStart.Add(1),
			Last: statsStart.Add(4 * time.Second), Buckets: []int{2, 0, 0, 0, 0}},
		{App: "flow", Level: LevelWarn, Pattern: "dial tcp <ip>:<n>: connection refused", Count: 1, First: refused,
			Last: refused, Buckets: []int{0, 0, 1, 0, 0}},
	}
	if err != nil || truncated || !reflect.DeepEqual(msgs, want) {
		t.Errorf("Messages = %+v, %v, %v, want %+v", msgs, truncated, err, want)
	}
	args := countArgs(`("service.name":="a\") or *" or "service.name":="" "container":="a\") or *")`+
		` "log.level":~"(?i)^(warn|warning|error|err|fatal|critical|panic)$"`, nameApp+patternPipes,
		`"service.name", "log.level", "_msg"`)
	if !reflect.DeepEqual(*got, args) {
		t.Errorf("arguments =\n%v, want\n%v", *got, args)
	}
	if n := strings.Count(patternPipes, " | replace_regexp ("); n != len(patternRules) {
		t.Errorf("%d of the %d pattern rules run in the store", n, len(patternRules))
	}
}

// The messages of a row of AppStats are that app's own, not those of an app in a container of its name.
func TestMessages_ofOneApp(t *testing.T) {
	own := map[string]string{ // what VictoriaLogs v1.56 finds with the query for each name
		`("service.name":="flow" or "service.name":="" "container":="flow")`:         "flow",
		`("service.name":="flow-hub" or "service.name":="" "container":="flow-hub")`: "flow-hub",
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cond, _, _ := strings.Cut(r.FormValue("query"), ` "log.level":~`)
		for query, app := range own {
			if cond == query {
				_, _ = io.WriteString(w, strings.ReplaceAll(messageAnswer, `"service.name":"flow"`,
					`"service.name":"`+app+`"`))
			}
		}
	}))
	defer srv.Close()
	for _, app := range own {
		msgs, _, err := New(srv.URL).Messages(t.Context(), statsStart, statsEnd, app, time.Minute)
		if err != nil || len(msgs) != 2 {
			t.Errorf("%s: %+v, %v, want 2 messages", app, msgs, err)
		}
		for _, m := range msgs {
			if m.App != app {
				t.Errorf("%s: a message of %s: %+v", app, m.App, m)
			}
		}
	}
}

// manyGroups is an answer with n groups of one line each.
func manyGroups(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, `{"n":"1","service.name":"a","host":"h%d","log.level":"error","_msg":"%s","steps":"[{\"first\":`+
			`\"2026-12-26T10:00:03Z\",\"last\":\"2026-12-26T10:00:03Z\",\"n\":\"1\"}]"}`+"\n", i, strings.Repeat("x", i%7))
	}
	return b.String()
}

func TestCounts_tooManyGroups(t *testing.T) {
	for n, over := range map[int]bool{maxGroups: false, maxGroups + 1: true} {
		c, _ := answering(t, queryPath, manyGroups(n))
		msgs, truncated, err := c.Messages(t.Context(), statsStart, statsEnd, "", time.Minute)
		sum := 0
		for _, m := range msgs {
			sum += m.Count
		}
		if err != nil || truncated != over || len(msgs) != 7 || sum != maxGroups {
			t.Errorf("%d groups: %d messages of %d lines, truncated %v, %v", n, len(msgs), sum, truncated, err)
		}
		if _, err := c.AppStats(t.Context(), statsStart, statsEnd, time.Minute); (err != nil) != over {
			t.Errorf("%d groups: AppStats: %v", n, err)
		}
		if _, err := c.Histogram(t.Context(), Filter{Start: statsStart, End: statsEnd}, time.Minute); (err != nil) != over {
			t.Errorf("%d groups: Histogram: %v", n, err)
		}
	}
}

func TestCounts_noLines(t *testing.T) {
	c, _ := answering(t, queryPath, "")
	if apps, err := c.AppStats(t.Context(), statsStart, statsEnd, time.Minute); err != nil || len(apps) != 0 {
		t.Errorf("AppStats = %v, %v", apps, err)
	}
	msgs, truncated, err := c.Messages(t.Context(), statsStart, statsEnd, "", time.Minute)
	if err != nil || truncated || len(msgs) != 0 {
		t.Errorf("Messages = %v, %v, %v", msgs, truncated, err)
	}
}

func TestCounts_garbled(t *testing.T) {
	row := func(first, n string) string {
		return `{"n":"1","steps":"[{\"first\":\"` + first + `\",\"last\":\"2026-12-26T10:01:00Z\",\"n\":\"` + n + `\"}]"}`
	}
	for name, body := range map[string]string{
		"no JSON":      "oops",
		"cut":          levelAnswer[:len(levelAnswer)/2],
		"no steps":     `{"n":"1"}`,
		"no number":    row("2026-12-26T10:01:00Z", "x"),
		"no time":      row("x", "1"),
		"too early":    row("2026-12-26T10:00:02.999999999Z", "1"),
		"after range":  row("2026-12-26T10:05:03Z", "1"),
		"a day before": row("2026-12-25T10:01:00Z", "1"),
	} {
		c, _ := answering(t, queryPath, body)
		if b, err := c.Histogram(t.Context(), Filter{Start: statsStart, End: statsEnd}, time.Minute); err == nil {
			t.Errorf("%s: Histogram = %v, want an error", name, b)
		}
		if a, err := c.AppStats(t.Context(), statsStart, statsEnd, time.Minute); err == nil {
			t.Errorf("%s: AppStats = %v, want an error", name, a)
		}
		if m, _, err := c.Messages(t.Context(), statsStart, statsEnd, "", time.Minute); err == nil {
			t.Errorf("%s: Messages = %v, want an error", name, m)
		}
	}
}

func TestCounts_refused(t *testing.T) {
	c := New("http://192.0.2.1") // never asked
	for name, tc := range map[string]struct {
		f    Filter
		step time.Duration
	}{
		"no step":    {Filter{Start: statsStart, End: statsEnd}, 0},
		"no range":   {Filter{Start: statsStart, End: statsStart}, time.Minute},
		"field name": {Filter{Start: statsStart, End: statsEnd, Fields: []FieldFilter{{"lab*", "x"}}}, time.Minute},
	} {
		if _, err := c.Histogram(t.Context(), tc.f, tc.step); err == nil {
			t.Errorf("%s: the query was sent", name)
		}
	}
}

func TestHasLines(t *testing.T) {
	for body, want := range map[string]bool{"": false, `{"_time":"2026-12-26T10:04:59.999999999Z"}` + "\n": true} {
		c, got := answering(t, queryPath, body)
		if found, err := c.HasLines(t.Context(), statsStart, statsEnd); err != nil || found != want {
			t.Errorf("%q: HasLines = %v, %v, want %v", body, found, err, want)
		}
		args := url.Values{"start": {"2026-12-26T10:00:03Z"}, "end": {"2026-12-26T10:05:03Z"},
			"query": {"* | fields _time | limit 1"}}
		if !reflect.DeepEqual(*got, args) {
			t.Errorf("arguments = %v, want %v", *got, args)
		}
	}
	c, _ := answering(t, queryPath, "oops")
	if found, err := c.HasLines(t.Context(), statsStart, statsEnd); err == nil || found {
		t.Errorf("garbled: HasLines = %v, %v, want an error", found, err)
	}
}

func TestPattern(t *testing.T) {
	for msg, want := range map[string]string{
		"":              "",
		"job 17 failed": "job <n> failed",
		"dial tcp 10.0.0.5:5432: connection refused":        "dial tcp <ip>:<n>: connection refused",
		"session 3F2504e0-4f89-11d3-9a0c-0305e82c3301 lost": "session <id> lost",
		"ref dcb73f67d350f05":                               "ref <id>",
		"commit 0123456789abcdef0123456789abcdef01234567":   "commit <id>",
		"goroutine at 0xc000123abc":                         "goroutine at <id>",
		// The one decimal digit may be anywhere.
		"1abcdefa abcd1efa abcdefa1 abcdefabc1": "<id> <id> <id> <id>",
		// A number stays one, however long: else "took … ns" would be two messages.
		"took 1234567 ns":    "took <n> ns",
		"took 123456789 ns":  "took <n> ns",
		"12ms v1.2.3 x86_64": "<n>ms v<n>.<n>.<n> x<n>_<n>",
		"id abc1234":         "id abc<n>", // 7 are too few
		// Words stay.
		"feedback deadbeef feedface defaced": "feedback deadbeef feedface defaced",
		"job <n> of <id> from <ip>":          "job <n> of <id> from <ip>",
		"Zürich 3 日本":                        "Zürich <n> 日本",
	} {
		if got := Pattern(msg); got != want {
			t.Errorf("Pattern(%q) = %q, want %q", msg, got, want)
		}
		if again := Pattern(want); again != want {
			t.Errorf("Pattern(%q) = %q, want it unchanged", want, again)
		}
	}
}
