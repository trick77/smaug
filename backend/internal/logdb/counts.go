package logdb

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// maxGroups is how many groups a counting query answers at most.
const maxGroups = 5000

// LevelCounts is a number of lines per Level; LevelNone's are those without a known one.
type LevelCounts [LevelError + 1]int

func (lc LevelCounts) sum() (n int) {
	for _, c := range lc {
		n += c
	}
	return n
}

// Bucket counts the lines of one step of a range, from Time on.
type Bucket struct {
	Time   time.Time
	Counts LevelCounts
}

// AppStat counts an app's lines.
type AppStat struct {
	App       string // as in Filter.OwnApp: the name it gives itself, else ServiceOf its container
	Hosts     []string
	Buckets   []Bucket  // as Histogram returns them
	LastError time.Time // the newest line of LevelError, zero without one
}

// Histogram counts the lines that match f per step of its range and per level; f.Limit does not matter. The steps
// begin at f.Start, all of them are returned, ascending, the last may reach beyond f.End.
func (c *Client) Histogram(ctx context.Context, f Filter, step time.Duration) ([]Bucket, error) {
	groups, err := c.count(ctx, f, step, "", levelField)
	if err != nil {
		return nil, err
	}
	buckets := emptyBuckets(f.Start, f.End, step)
	for _, g := range groups {
		addTo(buckets, g)
	}
	return buckets, nil
}

// AppStats counts the lines of [start, end) per app, in no particular order.
func (c *Client) AppStats(ctx context.Context, start, end time.Time, step time.Duration) ([]AppStat, error) {
	groups, err := c.count(ctx, Filter{Start: start, End: end}, step, nameApp, AppField, "host", levelField)
	if err != nil {
		return nil, err
	}
	var apps []AppStat
	index := map[string]int{}
	for _, g := range groups {
		name, host := g.by[AppField], g.by["host"]
		i, ok := index[name]
		if !ok {
			i = len(apps)
			index[name] = i
			apps = append(apps, AppStat{App: name, Buckets: emptyBuckets(start, end, step)})
		}
		app := &apps[i]
		if at, ok := slices.BinarySearch(app.Hosts, host); !ok {
			app.Hosts = slices.Insert(app.Hosts, at, host)
		}
		addTo(app.Buckets, g)
		if LevelOf(g.by[levelField]) != LevelError {
			continue
		}
		for _, s := range g.steps {
			if s.Last.After(app.LastError) {
				app.LastError = s.Last
			}
		}
	}
	return apps, nil
}

// AppNames returns the apps with lines in [start, end), named as in AppStat, sorted by name; of more than
// maxStreamValues those with the most lines. It costs a scan of the range, where StreamValues reads an index.
func (c *Client) AppNames(ctx context.Context, start, end time.Time) ([]string, error) {
	if !start.Before(end) {
		return nil, errors.New("log store: app names without a range")
	}
	// Counted first, named after: nameApp's regexp then runs per app and container, not per line.
	// One more than wanted: lines without any name are a row too.
	names, err := stats(ctx, c, Filter{Start: start, End: end}, "",
		fmt.Sprintf(`by (%[1]s, "container") count() n%[2]s | stats by (%[1]s) sum(n) n | sort by (n desc) limit %[3]d`,
			quote(AppField), nameApp, maxStreamValues+1),
		func(line map[string]string) (string, error) { return line[AppField], nil })
	if err != nil {
		return nil, err
	}
	names = slices.DeleteFunc(names, func(name string) bool { return name == "" })
	names = names[:min(len(names), maxStreamValues)]
	slices.Sort(names)
	return names, nil
}

// Total is the lines of one app or host by level.
type Total struct {
	Name   string
	Counts LevelCounts
}

// AppTotals counts the lines of [start, end) per app, named as in AppStat, most lines first, equal ones by name.
func (c *Client) AppTotals(ctx context.Context, start, end time.Time) ([]Total, error) {
	return c.totals(ctx, start, end, nameApp, AppField)
}

// HostTotals is AppTotals per host.
func (c *Client) HostTotals(ctx context.Context, start, end time.Time) ([]Total, error) {
	return c.totals(ctx, start, end, "", "host")
}

// totals counts the lines of [start, end) per value of the field by and level, after pipes as in count. More than
// maxGroups groups are an error.
func (c *Client) totals(ctx context.Context, start, end time.Time, pipes, by string) ([]Total, error) {
	if !start.Before(end) {
		return nil, errors.New("log store: counting without a range")
	}
	type row struct {
		name  string
		level Level
		n     int
	}
	rows, err := stats(ctx, c, Filter{Start: start, End: end}, pipes,
		fmt.Sprintf("by (%s, %s) count() n | limit %d", quote(by), quote(levelField), maxGroups+1),
		func(line map[string]string) (row, error) {
			n, err := strconv.Atoi(line["n"])
			return row{name: line[by], level: LevelOf(line[levelField]), n: n}, err
		})
	if err != nil {
		return nil, err
	}
	if len(rows) > maxGroups {
		return nil, fmt.Errorf("log store: more than %d groups", maxGroups)
	}
	byName := map[string]LevelCounts{}
	for _, r := range rows {
		counts := byName[r.name]
		counts[r.level] += r.n // several spellings are one level
		byName[r.name] = counts
	}
	all := make([]Total, 0, len(byName))
	for name, counts := range byName {
		all = append(all, Total{Name: name, Counts: counts})
	}
	slices.SortFunc(all, func(a, b Total) int {
		return cmp.Or(cmp.Compare(b.Counts.sum(), a.Counts.sum()), cmp.Compare(a.Name, b.Name))
	})
	return all, nil
}

// HasLines reports whether any line lies in [start, end), unless field is "" one that has this field. The store stops
// at the first one.
func (c *Client) HasLines(ctx context.Context, start, end time.Time, field string) (found bool, err error) {
	cond := "*"
	if field != "" {
		cond = quote(field) + `:!""`
	}
	args := rangeArgs(start, end)
	args.Set("query", cond+" | fields _time | limit 1")
	err = c.read(ctx, "/select/logsql/query", args, func(dec *json.Decoder) error {
		var line map[string]string
		if err := dec.Decode(&line); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		found = true
		return nil
	})
	return found, err
}

// oneOffSuffix is what `docker compose run` ends a container's name in, with underscores before Compose v2; the store
// reads the same syntax.
const oneOffSuffix = `(?:-run-|_run_)[0-9a-f]{12}`

var oneOffRE = regexp.MustCompile(oneOffSuffix + "$")

// ServiceOf names the app of a line without an AppField: its container's name without a one-off run's suffix. That is
// random: with it every run of `docker compose run --rm` would be another app with new patterns, and no mute would
// last.
func ServiceOf(container string) string { return oneOffRE.ReplaceAllString(container, "") }

// nameApp gives a line without an AppField there what ServiceOf makes of its container's name. In the store, not from
// its answer: every run would count as a group.
var nameApp = fmt.Sprintf(` | replace_regexp if (%[1]s:="") (%[2]s, "") at "container"`+
	` | format if (%[1]s:="") "<container>" as %[1]s`, quote(AppField), quote(oneOffSuffix+"$"))

// group is the lines with the same values of the fields counted by.
type group struct {
	by    map[string]string // a field no line of the group has is missing
	steps []stepCount
}

// stepCount is a group's lines in one step of the range, the index-th.
type stepCount struct {
	N     int       `json:"n,string"`
	First time.Time `json:"first"`
	Last  time.Time `json:"last"`
	index int
}

// count counts the lines that match f per step of its range and per value of the fields by, after pipes (each with
// its leading " | "). More than maxGroups groups are an error.
//
// The store counts twice: per step first, then it folds a group's steps into one row, so that the limit counts whole
// groups. A step without lines is not in its answer.
func (c *Client) count(ctx context.Context, f Filter, step time.Duration, pipes string, by ...string) ([]group, error) {
	if step <= 0 || !f.Start.Before(f.End) {
		return nil, errors.New("log store: counting without a range or a step")
	}
	quoted := make([]string, len(by))
	for i, name := range by {
		quoted[i] = quote(name)
	}
	fields := strings.Join(quoted, ", ")
	n := steps(f.Start, f.End, step)
	groups, err := stats(ctx, c, f, pipes, fmt.Sprintf(
		"by (_time:%dns offset %dns, %s) count() n, min(_time) first, max(_time) last"+
			" | stats by (%s) sum(n) n, json_values(n, first, last) steps | sort by (n desc) limit %d",
		step, stepOffset(f.Start, step), fields, fields, maxGroups+1),
		func(row map[string]string) (group, error) {
			g := group{by: row}
			if err := json.Unmarshal([]byte(row["steps"]), &g.steps); err != nil {
				return g, err
			}
			for i := range g.steps {
				s := &g.steps[i]
				if s.index = int(s.First.Sub(f.Start) / step); s.First.Before(f.Start) || s.index >= n {
					return g, fmt.Errorf("a line at %s, outside the range", s.First)
				}
			}
			delete(row, "n")
			delete(row, "steps")
			return g, nil
		})
	if err != nil {
		return nil, err
	}
	if len(groups) > maxGroups {
		return nil, fmt.Errorf("log store: more than %d groups", maxGroups)
	}
	return groups, nil
}

// steps is how many steps [start, end) has, a last shorter one included.
func steps(start, end time.Time, step time.Duration) int {
	return int((end.Sub(start)-1)/step) + 1
}

func emptyBuckets(start, end time.Time, step time.Duration) []Bucket {
	buckets := make([]Bucket, steps(start, end, step))
	for i := range buckets {
		buckets[i].Time = start.Add(time.Duration(i) * step)
	}
	return buckets
}

// addTo adds g, counted by level among others, to the buckets of the same range and step.
func addTo(buckets []Bucket, g group) {
	level := LevelOf(g.by[levelField])
	for _, s := range g.steps {
		buckets[s.index].Counts[level] += s.N
	}
}
