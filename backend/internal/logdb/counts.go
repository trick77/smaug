package logdb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"
)

// maxGroups is how many groups a counting query answers at most, the largest ones.
const maxGroups = 5000

var errTooManyGroups = fmt.Errorf("log store: more than %d groups", maxGroups)

// LevelCounts is a number of lines per Level; LevelNone's are those without a known one.
type LevelCounts [LevelError + 1]int

// Bucket counts the lines of one step of a range, from Time on.
type Bucket struct {
	Time   time.Time
	Counts LevelCounts
}

// AppStat counts an app's lines.
type AppStat struct {
	App       string // as in Filter.OwnApp: the name it gives itself, else its container's
	Hosts     []string
	Buckets   []Bucket  // as Histogram returns them
	LastError time.Time // the newest line of LevelError, zero without one
}

// MessageStat counts the lines of an app that say the same at the same level.
type MessageStat struct {
	App         string
	Level       Level
	Pattern     string // see Pattern
	Count       int
	First, Last time.Time
	Buckets     []int // the count per step of the range
}

// Histogram counts the lines that match f per step of its range and per level; f.Limit does not matter. The steps
// begin at f.Start, all of them are returned, ascending, the last may reach beyond f.End.
func (c *Client) Histogram(ctx context.Context, f Filter, step time.Duration) ([]Bucket, error) {
	groups, more, err := c.count(ctx, f, step, "", levelField)
	if err != nil {
		return nil, err
	}
	if more {
		return nil, errTooManyGroups
	}
	buckets := emptyBuckets(f.Start, f.End, step)
	for _, g := range groups {
		addTo(buckets, g)
	}
	return buckets, nil
}

// AppStats counts the lines of [start, end) per app, in no particular order.
func (c *Client) AppStats(ctx context.Context, start, end time.Time, step time.Duration) ([]AppStat, error) {
	groups, more, err := c.count(ctx, Filter{Start: start, End: end}, step, nameApp, AppField, "host", levelField)
	if err != nil {
		return nil, err
	}
	if more {
		return nil, errTooManyGroups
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

// Messages counts the lines of [start, end) from LevelWarn up per app, level and Pattern, in no particular order. app
// is as in Filter.OwnApp: unless it is "", every row's App is app. truncated reports that there are more than
// maxGroups: the rarest are missing.
func (c *Client) Messages(ctx context.Context, start, end time.Time, app string, step time.Duration) (
	msgs []MessageStat, truncated bool, err error,
) {
	f := Filter{Start: start, End: end, OwnApp: app, MinLevel: LevelWarn}
	groups, truncated, err := c.count(ctx, f, step, nameApp+patternPipes, AppField, levelField, "_msg")
	if err != nil {
		return nil, false, err
	}
	type key struct {
		app, pattern string
		level        Level
	}
	index := map[key]int{}
	for _, g := range groups {
		k := key{g.by[AppField], Pattern(g.by["_msg"]), LevelOf(g.by[levelField])}
		i, ok := index[k]
		if !ok {
			i = len(msgs)
			index[k] = i
			msgs = append(msgs, MessageStat{App: k.app, Level: k.level, Pattern: k.pattern,
				Buckets: make([]int, steps(start, end, step))})
		}
		m := &msgs[i]
		for _, s := range g.steps {
			m.Count += s.N
			m.Buckets[s.index] += s.N
			if m.First.IsZero() || s.First.Before(m.First) {
				m.First = s.First
			}
			if s.Last.After(m.Last) {
				m.Last = s.Last
			}
		}
	}
	return msgs, truncated, nil
}

// HasLines reports whether any line lies in [start, end). It costs no scan: the store stops at the first one.
func (c *Client) HasLines(ctx context.Context, start, end time.Time) (found bool, err error) {
	args := rangeArgs(start, end)
	args.Set("query", "* | fields _time | limit 1")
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

// patternRules make a Pattern, each on what the one before left. Their order counts: addresses and UUIDs hold digits,
// and a bare number of 8 digits and more is a number, no hex id.
var patternRules = []struct {
	re          *regexp.Regexp
	placeholder string
}{
	{regexp.MustCompile(`\b[0-9a-fA-F]{8}(?:-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}\b`), "<id>"},
	{regexp.MustCompile(`\b[0-9]{1,3}(?:\.[0-9]{1,3}){3}\b`), "<ip>"},
	{regexp.MustCompile(`\b[0-9]+\b`), "<n>"},
	{hexID(), "<id>"},
	{regexp.MustCompile(`[0-9]+`), "<n>"},
}

// hexID matches 8 and more hex digits with a decimal one among them, which spares words such as "deadbeef". RE2 has no
// lookahead for that: each alternative has the first decimal one elsewhere.
func hexID() *regexp.Regexp {
	const minLen = 8
	var alts []string
	for i := range minLen - 1 {
		alts = append(alts, fmt.Sprintf(`[a-fA-F]{%d}[0-9][0-9a-fA-F]{%d,}`, i, minLen-1-i))
	}
	alts = append(alts, fmt.Sprintf(`[a-fA-F]{%d,}[0-9][0-9a-fA-F]*`, minLen-1))
	return regexp.MustCompile(`\b(?:0[xX])?(?:` + strings.Join(alts, "|") + `)\b`)
}

// Pattern is what a message has in common with others of its kind: "<ip>" for an IPv4 address, "<id>" for a UUID or
// a hex id, "<n>" for any other run of digits.
func Pattern(msg string) string {
	for _, r := range patternRules {
		msg = r.re.ReplaceAllLiteralString(msg, r.placeholder)
	}
	return msg
}

// nameApp gives a line without an AppField its container's name there.
var nameApp = fmt.Sprintf(` | format if (%s:="") "<container>" as %s`, quote(AppField), quote(AppField))

// patternPipes makes the store replace each message by its Pattern before it counts: ids would else make a group of
// every line. Its own collapse_nums (v1.56) takes "deadbeef" for a number and leaves hex ids of an odd length.
var patternPipes = func() string {
	var pipes strings.Builder
	for _, r := range patternRules {
		fmt.Fprintf(&pipes, " | replace_regexp (%s, %s) at _msg", quote(r.re.String()), quote(r.placeholder))
	}
	return pipes.String()
}()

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
// its leading " | "). more reports that there are more than the maxGroups largest groups it returns.
//
// The store counts twice: per step first, then it folds a group's steps into one row, so that the limit cuts whole
// groups. A step without lines is not in its answer.
func (c *Client) count(ctx context.Context, f Filter, step time.Duration, pipes string, by ...string) (
	groups []group, more bool, err error,
) {
	if step <= 0 || !f.Start.Before(f.End) {
		return nil, false, errors.New("log store: counting without a range or a step")
	}
	quoted := make([]string, len(by))
	for i, name := range by {
		quoted[i] = quote(name)
	}
	fields := strings.Join(quoted, ", ")
	n := steps(f.Start, f.End, step)
	groups, err = stats(ctx, c, f, pipes, fmt.Sprintf(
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
		return nil, false, err
	}
	return groups[:min(len(groups), maxGroups)], len(groups) > maxGroups, nil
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
