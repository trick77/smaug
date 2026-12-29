package logdb

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/trick77/smaug/internal/linelevel"
)

const (
	// maxResponse limits what an answer may take in memory.
	maxResponse = 64 << 20
	// maxStreamValues is how many values StreamValues asks for.
	maxStreamValues = 1000
	// levelField holds an ECS line's severity.
	levelField = "log.level"
	// AppField holds the name an app gives itself in its ECS lines.
	AppField = "service.name"
	// PatternField holds the id of the line's pattern, set by the hub.
	PatternField = "pattern"
	// maxQuery is how long a query filled up with pattern ids gets, in bytes. The store refuses one above 16 KiB, the
	// rest is for the pipes that count lines.
	maxQuery = 16<<10 - 512
	// anyPattern is as long as any id of a pattern.
	anyPattern = "0123456789abcdef"
)

// Level is a severity rank; LevelNone = no or unknown log.level.
type Level int

// The ranks, ascending.
const (
	LevelNone Level = iota
	LevelDebug
	LevelInfo
	LevelWarn
	LevelError
)

// levelNames are the ranks' own names; the other spellings stand in linelevel.
var levelNames = [...]string{
	LevelNone:  "",
	LevelDebug: linelevel.Debug,
	LevelInfo:  linelevel.Info,
	LevelWarn:  linelevel.Warn,
	LevelError: linelevel.Error,
}

// LevelOf is the rank of a log.level value, whatever its case.
func LevelOf(name string) Level {
	level, _ := ParseLevel(linelevel.Named(name))
	return level
}

func (l Level) String() string {
	if l < LevelNone || l > LevelError {
		return ""
	}
	return levelNames[l]
}

// ParseLevel reads a rank's own name, as String writes it; false for anything else, "" included.
func ParseLevel(s string) (Level, bool) {
	for l := LevelDebug; l <= LevelError; l++ {
		if l.String() == s {
			return l, true
		}
	}
	return LevelNone, false
}

// FieldFilter wants a field to have exactly this value; "" also matches a line without the field.
type FieldFilter struct{ Name, Value string }

// Filter selects log lines: all of its conditions must hold.
type Filter struct {
	Start, End time.Time // [Start, End)
	// Terms must each occur as whole words in the message or in any other field, whatever their case.
	Terms []string
	// Host, Container and Stream match exactly, "" = any.
	Host, Container, Stream string
	// App matches the AppField or, since a raw line has none, the container's name; "" = any.
	App string
	// OwnApp matches what AppStats counts under this name: the AppField or, only where a line has none, the container's
	// name, with a one-off run's suffix too (see ServiceOf); "" = any. It must be UTF-8, it goes into a regexp.
	OwnApp string
	// MinLevel is the lowest rank wanted, LevelNone = any. A line without a known log.level has none and never matches.
	MinLevel Level
	Fields   []FieldFilter // see Filterable
	// Patterns wants the PatternField to be one of these, none = any.
	Patterns []string
	// NotPatterns leaves out the lines whose PatternField is one of these; lines without the field stay.
	NotPatterns []string
	Limit       int // above 0
}

// Filterable reports whether a FieldFilter can name the field. The store reads its own fields in a syntax of their
// own, and a trailing * as "every field that starts so", quoted or not.
func Filterable(name string) bool {
	switch name {
	case "", "_time", "_stream", "_stream_id":
		return false
	}
	return !strings.HasSuffix(name, "*")
}

// Query returns the newest lines that match f, newest first, at most f.Limit. A Record's Fields are never nil.
func (c *Client) Query(ctx context.Context, f Filter) ([]Record, error) {
	if f.Limit <= 0 {
		return nil, errors.New("log store: query without a limit") // the store would take 0 for "all"
	}
	if err := checkFields(f); err != nil {
		return nil, err
	}
	args := rangeArgs(f.Start, f.End)
	args.Set("query", logsQL(f))
	args.Set("limit", strconv.Itoa(f.Limit)) // the newest ones, in whatever order they were inserted
	recs, err := readLines(ctx, c, args, toRecord)
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(recs, func(a, b Record) int { return b.Time.Compare(a.Time) }) // the store promises no order
	return recs[:min(len(recs), f.Limit)], nil
}

// checkFields refuses an f with a field the store would misread.
func checkFields(f Filter) error {
	for _, ff := range f.Fields {
		if !Filterable(ff.Name) {
			return fmt.Errorf("log store: cannot filter by field %q", ff.Name)
		}
	}
	return nil
}

// readLines sends args to the query endpoint and converts each line of the answer; one that fails fails the call.
func readLines[T any](ctx context.Context, c *Client, args url.Values, convert func(map[string]string) (T, error)) ([]T, error) {
	var all []T
	err := c.read(ctx, "/select/logsql/query", args, func(dec *json.Decoder) error {
		for {
			var line map[string]string
			if err := dec.Decode(&line); errors.Is(err, io.EOF) {
				return nil
			} else if err != nil {
				return err
			}
			v, err := convert(line)
			if err != nil {
				return err
			}
			all = append(all, v)
		}
	})
	if err != nil {
		return nil, err
	}
	return all, nil
}

// toRecord takes over line, one of the store's answer.
func toRecord(line map[string]string) (Record, error) {
	ts, err := time.Parse(time.RFC3339Nano, line["_time"])
	if err != nil {
		return Record{}, err
	}
	rec := Record{Time: ts, Msg: line["_msg"], Fields: line}
	maps.DeleteFunc(line, func(name, _ string) bool {
		return name == "_time" || name == "_msg" || name == "_stream" || name == "_stream_id"
	})
	return rec, nil
}

// StreamValues returns the values the stream field has in lines of [start, end), sorted, at most maxStreamValues.
func (c *Client) StreamValues(ctx context.Context, field string, start, end time.Time) ([]string, error) {
	return c.values(ctx, "/select/logsql/stream_field_values", field, start, end)
}

// FieldValues is StreamValues for any field. It costs a scan of the range, where StreamValues reads an index.
func (c *Client) FieldValues(ctx context.Context, field string, start, end time.Time) ([]string, error) {
	return c.values(ctx, "/select/logsql/field_values", field, start, end)
}

// values asks path for field's values, "" (a line without the field) left out.
func (c *Client) values(ctx context.Context, path, field string, start, end time.Time) ([]string, error) {
	args := rangeArgs(start, end)
	args.Set("query", "*")
	args.Set("field", field)
	args.Set("limit", strconv.Itoa(maxStreamValues))
	var answer struct {
		Values []struct {
			Value string `json:"value"`
		} `json:"values"`
	}
	err := c.read(ctx, path, args, func(dec *json.Decoder) error {
		return dec.Decode(&answer)
	})
	if err != nil {
		return nil, err
	}
	values := make([]string, 0, len(answer.Values))
	for _, v := range answer.Values {
		if v.Value != "" {
			values = append(values, v.Value)
		}
	}
	slices.Sort(values)
	return values, nil
}

// read sends args to path and hands the answer to decode. As a POST: a long filter fits, and an error of the HTTP
// client, which quotes the URL, does not carry it into the hub's log.
func (c *Client) read(ctx context.Context, path string, args url.Values, decode func(*json.Decoder) error) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+path, strings.NewReader(args.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("log store: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		start, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("log store: query answered status %d: %s", resp.StatusCode, bytes.TrimSpace(start))
	}
	body := &io.LimitedReader{R: resp.Body, N: maxResponse + 1}
	err = decode(json.NewDecoder(body))
	if body.N <= 0 { // first: the cut shows as a decoding error, or as none at the end of a line
		return fmt.Errorf("log store: answer longer than %d bytes", maxResponse)
	}
	if err != nil {
		return fmt.Errorf("log store: read answer: %w", err)
	}
	return nil
}

// The store counts time in unix nanoseconds and answers an empty 200 when a bound does not fit.
var (
	minTime = time.Unix(0, math.MinInt64)
	maxTime = time.Unix(0, math.MaxInt64)
)

// rangeArgs is [start, end) as the store's read endpoints take it: exact to the nanosecond, end exclusive.
func rangeArgs(start, end time.Time) url.Values {
	arg := func(t time.Time) []string {
		if t.Before(minTime) {
			t = minTime
		}
		if t.After(maxTime) {
			t = maxTime
		}
		return []string{t.UTC().Format(time.RFC3339Nano)}
	}
	return url.Values{"start": arg(start), "end": arg(end)}
}

// logsQL is f's conditions as a LogsQL query, without the time range and the limit.
func logsQL(f Filter) string {
	var conds []string
	for _, term := range f.Terms {
		conds = append(conds, "*:i("+quote(term)+")") // *: any field, _msg among them; i(): any case
	}
	exact := func(name, value string) { conds = append(conds, quote(name)+":="+quote(value)) }
	if f.Host != "" {
		exact("host", f.Host)
	}
	if f.Container != "" {
		// A one-off run's full name stands in container_run, on older lines in container.
		conds = append(conds, `("container":=`+quote(f.Container)+` or "container_run":=`+quote(f.Container)+")")
	}
	if f.Stream != "" {
		exact("stream", f.Stream)
	}
	if f.App != "" {
		conds = append(conds, "("+quote(AppField)+":="+quote(f.App)+` or "container":=`+quote(f.App)+")")
	}
	if f.OwnApp != "" {
		// AND binds tighter than or; :="" matches a line without the field.
		conds = append(conds, "("+quote(AppField)+":="+quote(f.OwnApp)+" or "+
			quote(AppField)+`:="" "container":~`+quote("^"+regexp.QuoteMeta(f.OwnApp)+"(?:"+oneOffSuffix+")?$")+")")
	}
	if f.MinLevel > LevelNone {
		var names []string
		for l := f.MinLevel; l <= LevelError; l++ {
			for _, n := range linelevel.Spellings(l.String()) {
				names = append(names, regexp.QuoteMeta(n))
			}
		}
		// Not i(): it finds a word within the value too.
		conds = append(conds, quote(levelField)+":~"+quote("(?i)^("+strings.Join(names, "|")+")$"))
	}
	for _, ff := range f.Fields {
		exact(ff.Name, ff.Value)
	}
	if in := patternIn(f.Patterns); in != "" {
		conds = append(conds, in)
	}
	if in := patternIn(f.NotPatterns); in != "" {
		conds = append(conds, "!"+in)
	}
	if len(conds) == 0 {
		return "*"
	}
	return strings.Join(conds, " ") // a space is AND
}

// patternIn is the condition that a line's pattern is one of ids, "" without any. An empty id is skipped: to the
// store it means the lines without the field.
func patternIn(ids []string) string {
	var quoted []string
	for _, id := range ids {
		if id != "" {
			quoted = append(quoted, quote(id))
		}
	}
	if len(quoted) == 0 {
		return ""
	}
	return quote(PatternField) + ":in(" + strings.Join(quoted, ",") + ")"
}

// PatternRoom is how many ids f's Patterns and NotPatterns can hold together before its query is too long for the
// store, those it has not counted. It can be 0.
func PatternRoom(f Filter) int {
	// One in each list: both conditions' own bytes are counted.
	f.Patterns, f.NotPatterns = []string{anyPattern}, []string{anyPattern}
	perID := len(quote(anyPattern) + ",")
	return max(maxQuery-len(logsQL(f))+2*perID, 0) / perID
}

// FoldCounts is counts by ID, those of a pattern that has a group in groupOf added to the group's.
func FoldCounts(counts []PatternCount, groupOf map[string]string) map[string]PatternCount {
	out := make(map[string]PatternCount, len(counts))
	for _, c := range counts {
		if group, ok := groupOf[c.ID]; ok {
			c.ID = group
		}
		if sum, ok := out[c.ID]; ok {
			c.Count += sum.Count
			if sum.First.Before(c.First) {
				c.First = sum.First
			}
			if sum.Last.After(c.Last) {
				c.Last = sum.Last
			}
		}
		out[c.ID] = c
	}
	return out
}

// quote is s as a LogsQL string literal, which follows Go's syntax. Nothing a user typed goes into a query without it.
func quote(s string) string { return strconv.Quote(s) }
