package logdb

import (
	"fmt"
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
	args := countArgs(`*`, ` | replace_regexp if ("service.name":="") ("(?:-run-|_run_)[0-9a-f]{12}$", "") at "container"`+
		` | format if ("service.name":="") "<container>" as "service.name"`, `"service.name", "host", "log.level"`)
	if !reflect.DeepEqual(*got, args) {
		t.Errorf("arguments =\n%v, want\n%v", *got, args)
	}
}

// The answer to raw and error lines of ipverse-core-run-0a1b2c3d4e5f on web2, and of two more runs and the plain
// container on web1.
func TestAppStats_oneOffRuns(t *testing.T) {
	c, _ := answering(t, queryPath, `{"n":"2","service.name":"ipverse-core","host":"web1","log.level":"error","steps":"[{\"first\":\"2026-12-26T10:01:04Z\",\"last\":\"2026-12-26T10:01:04Z\",\"n\":\"1\"},{\"first\":\"2026-12-26T10:03:04Z\",\"last\":\"2026-12-26T10:03:04Z\",\"n\":\"1\"}]"}
{"n":"1","service.name":"ipverse-core","host":"web2","steps":"[{\"first\":\"2026-12-26T10:00:07Z\",\"last\":\"2026-12-26T10:00:07Z\",\"n\":\"1\"}]"}
{"n":"1","service.name":"ipverse-core","host":"web1","steps":"[{\"first\":\"2026-12-26T10:03:05Z\",\"last\":\"2026-12-26T10:03:05Z\",\"n\":\"1\"}]"}
`)
	apps, err := c.AppStats(t.Context(), statsStart, statsEnd, time.Minute)
	want := []AppStat{{App: "ipverse-core", Hosts: []string{"web1", "web2"},
		LastError: time.Date(2026, 12, 26, 10, 3, 4, 0, time.UTC),
		Buckets: statsBuckets(map[int]LevelCounts{0: {LevelNone: 1}, 1: {LevelError: 1},
			3: {LevelNone: 1, LevelError: 1}})}}
	if err != nil || !reflect.DeepEqual(apps, want) {
		t.Errorf("AppStats = %+v, %v, want %+v", apps, err, want)
	}
}

// totalsArgs are the arguments of a query for totals over the range: pipes, then by the field.
func totalsArgs(pipes, by string) url.Values {
	return url.Values{"start": {"2026-12-26T10:00:03Z"}, "end": {"2026-12-26T10:05:03Z"}, "query": {"* " + pipes +
		" | stats by (" + by + `, "log.level") count() n | limit 5001`}}
}

func TestAppTotals(t *testing.T) {
	c, got := answering(t, queryPath, `{"service.name":"trakk","log.level":"info","n":"4"}
{"service.name":"flow","log.level":"warn","n":"1"}
{"service.name":"flow","log.level":"Warning","n":"2"}
{"service.name":"flow","log.level":"err","n":"3"}
{"service.name":"flow","log.level":"fatal","n":"4"}
{"service.name":"flow","log.level":"trace","n":"5"}
{"service.name":"flow","n":"6"}
{"service.name":"netra","log.level":"debug","n":"4"}
`)
	totals, err := c.AppTotals(t.Context(), statsStart, statsEnd)
	want := []Total{
		{"flow", LevelCounts{LevelNone: 11, LevelWarn: 3, LevelError: 7}},
		{"netra", LevelCounts{LevelDebug: 4}},
		{"trakk", LevelCounts{LevelInfo: 4}},
	}
	if err != nil || !reflect.DeepEqual(totals, want) {
		t.Errorf("AppTotals = %v, %v, want %v", totals, err, want)
	}
	args := totalsArgs(` | replace_regexp if ("service.name":="") ("(?:-run-|_run_)[0-9a-f]{12}$", "") at "container"`+
		` | format if ("service.name":="") "<container>" as "service.name"`, `"service.name"`)
	if !reflect.DeepEqual(*got, args) {
		t.Errorf("arguments =\n%v, want\n%v", *got, args)
	}
}

func TestHostTotals(t *testing.T) {
	c, got := answering(t, queryPath, `{"host":"web1","n":"1"}
{"host":"web2","log.level":"error","n":"2"}
`)
	totals, err := c.HostTotals(t.Context(), statsStart, statsEnd)
	want := []Total{{"web2", LevelCounts{LevelError: 2}}, {"web1", LevelCounts{LevelNone: 1}}}
	if err != nil || !reflect.DeepEqual(totals, want) {
		t.Errorf("HostTotals = %v, %v, want %v", totals, err, want)
	}
	if args := totalsArgs("", `"host"`); !reflect.DeepEqual(*got, args) {
		t.Errorf("arguments =\n%v, want\n%v", *got, args)
	}
}

func TestTotals_edges(t *testing.T) {
	c, _ := answering(t, queryPath, "")
	if totals, err := c.HostTotals(t.Context(), statsStart, statsEnd); err != nil || len(totals) != 0 {
		t.Errorf("no lines: HostTotals = %v, %v", totals, err)
	}
	if _, err := c.HostTotals(t.Context(), statsStart, statsStart); err == nil {
		t.Error("no range: no error")
	}
	for name, tc := range map[string]struct {
		body string
		fail bool
	}{
		"no number":       {`{"host":"a","n":"x"}`, true},
		"as many as fit":  {manyGroups(maxGroups), false},
		"too many groups": {manyGroups(maxGroups + 1), true},
	} {
		c, _ := answering(t, queryPath, tc.body)
		if _, err := c.HostTotals(t.Context(), statsStart, statsEnd); (err != nil) != tc.fail {
			t.Errorf("%s: HostTotals: %v", name, err)
		}
	}
}

// The answer to lines of the ECS app trakk, the raw container postgres, ipverse-core (its own name and a one-off run's
// raw lines), the journal's docker.service and one without a container.
func TestAppNames(t *testing.T) {
	c, got := answering(t, queryPath, `{"service.name":"trakk","n":"9"}
{"service.name":"postgres","n":"5"}
{"service.name":"","n":"4"}
{"service.name":"ipverse-core","n":"3"}
{"service.name":"docker.service","n":"1"}
`)
	names, err := c.AppNames(t.Context(), statsStart, statsEnd)
	if want := []string{"docker.service", "ipverse-core", "postgres", "trakk"}; err != nil || !reflect.DeepEqual(names, want) {
		t.Errorf("AppNames = %v, %v, want %v", names, err, want)
	}
	args := url.Values{"start": {"2026-12-26T10:00:03Z"}, "end": {"2026-12-26T10:05:03Z"}, "query": {
		`*  | stats by ("service.name", "container") count() n` +
			` | replace_regexp if ("service.name":="") ("(?:-run-|_run_)[0-9a-f]{12}$", "") at "container"` +
			` | format if ("service.name":="") "<container>" as "service.name"` +
			` | stats by ("service.name") sum(n) n | sort by (n desc) limit 1001`}}
	if !reflect.DeepEqual(*got, args) {
		t.Errorf("arguments =\n%v, want\n%v", *got, args)
	}
}

func TestAppNames_edges(t *testing.T) {
	c, _ := answering(t, queryPath, "")
	if names, err := c.AppNames(t.Context(), statsStart, statsEnd); err != nil || len(names) != 0 {
		t.Errorf("no lines: AppNames = %v, %v", names, err)
	}
	if _, err := c.AppNames(t.Context(), statsStart, statsStart); err == nil {
		t.Error("no range: no error")
	}
	// Most lines first, as asked for: the last one is too many.
	var b strings.Builder
	for i := range maxStreamValues + 1 {
		fmt.Fprintf(&b, `{"service.name":"a%04d","n":"%d"}`+"\n", maxStreamValues-i, 2*maxStreamValues-i)
	}
	c, _ = answering(t, queryPath, b.String())
	names, err := c.AppNames(t.Context(), statsStart, statsEnd)
	if err != nil || len(names) != maxStreamValues || names[0] != "a0001" || names[len(names)-1] != "a1000" {
		t.Errorf("too many: %d names, %v, want the %d with the most lines", len(names), err, maxStreamValues)
	}
}

func TestServiceOf(t *testing.T) {
	for name, want := range map[string]string{
		"ipverse-core-run-0a1b2c3d4e5f": "ipverse-core",
		"ipverse_core_run_0a1b2c3d4e5f": "ipverse_core",
		"ipverse-core":                  "ipverse-core",
		"app-run-0a1b2c3d4e5":           "app-run-0a1b2c3d4e5",
		"app-run-0A1B2C3D4E5F":          "app-run-0A1B2C3D4E5F",
		"app-run-0a1b2c3d4e5f-1":        "app-run-0a1b2c3d4e5f-1",
		"app-run_0a1b2c3d4e5f":          "app-run_0a1b2c3d4e5f",
	} {
		if got := ServiceOf(name); got != want {
			t.Errorf("ServiceOf(%q) = %q, want %q", name, got, want)
		}
	}
}

// manyGroups is an answer with n groups of one line each.
func manyGroups(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, `{"n":"1","service.name":"a","host":"h%d","log.level":"error","steps":"[{\"first\":`+
			`\"2026-12-26T10:00:03Z\",\"last\":\"2026-12-26T10:00:03Z\",\"n\":\"1\"}]"}`+"\n", i)
	}
	return b.String()
}

func TestCounts_tooManyGroups(t *testing.T) {
	for n, over := range map[int]bool{maxGroups: false, maxGroups + 1: true} {
		c, _ := answering(t, queryPath, manyGroups(n))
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
		for field, query := range map[string]string{"": "* | fields _time | limit 1",
			PatternField: `"pattern":!"" | fields _time | limit 1`} {
			c, got := answering(t, queryPath, body)
			if found, err := c.HasLines(t.Context(), statsStart, statsEnd, field); err != nil || found != want {
				t.Errorf("%q: HasLines(%q) = %v, %v, want %v", body, field, found, err, want)
			}
			args := url.Values{"start": {"2026-12-26T10:00:03Z"}, "end": {"2026-12-26T10:05:03Z"}, "query": {query}}
			if !reflect.DeepEqual(*got, args) {
				t.Errorf("arguments = %v, want %v", *got, args)
			}
		}
	}
	c, _ := answering(t, queryPath, "oops")
	if found, err := c.HasLines(t.Context(), statsStart, statsEnd, ""); err == nil || found {
		t.Errorf("garbled: HasLines = %v, %v, want an error", found, err)
	}
}
