package logdb

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"
)

// PatternCount is how many lines have a pattern, and the newest one's time.
type PatternCount struct {
	ID    string
	Count int64
	Last  time.Time
}

// PatternBucket is how many lines have a pattern within one time step.
type PatternBucket struct {
	ID    string
	Time  time.Time // the step's start
	Count int64
}

// PatternCounts counts the lines that match f per PatternField value, by ID. Lines without the field are left out,
// f.Limit is ignored.
func (c *Client) PatternCounts(ctx context.Context, f Filter) ([]PatternCount, error) {
	counts, err := stats(ctx, c, f, quote(PatternField)+`:!""`,
		"by ("+quote(PatternField)+") count() as hits, max(_time) as last",
		func(line map[string]string) (PatternCount, error) {
			id, hits, last, err := statsRow(line, "last")
			return PatternCount{ID: id, Count: hits, Last: last}, err
		})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(counts, func(a, b PatternCount) int { return cmp.Compare(a.ID, b.ID) })
	return counts, nil
}

// PatternHits counts the lines that match f and have one of the patterns ids, per id and step, by ID and then Time.
// Steps are aligned to the unix epoch, not to f.Start, so the first may begin before it. A step without lines is
// absent. f.Limit is ignored.
func (c *Client) PatternHits(ctx context.Context, f Filter, ids []string, step time.Duration) ([]PatternBucket, error) {
	if step <= 0 {
		return nil, fmt.Errorf("log store: step %s is not above 0", step)
	}
	in := patternIn(ids)
	if in == "" {
		return nil, nil
	}
	buckets, err := stats(ctx, c, f, in,
		"by ("+quote(PatternField)+", _time:"+strconv.FormatInt(int64(step), 10)+"ns) count() as hits",
		func(line map[string]string) (PatternBucket, error) {
			id, hits, start, err := statsRow(line, "_time")
			return PatternBucket{ID: id, Time: start, Count: hits}, err
		})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(buckets, func(a, b PatternBucket) int {
		return cmp.Or(cmp.Compare(a.ID, b.ID), a.Time.Compare(b.Time))
	})
	return buckets, nil
}

// stats runs the stats pipe over the lines that match f and cond. No limit argument: it would cut the result's rows.
func stats[T any](ctx context.Context, c *Client, f Filter, cond, pipe string, convert func(map[string]string) (T, error)) ([]T, error) {
	if err := checkFields(f); err != nil {
		return nil, err
	}
	args := rangeArgs(f.Start, f.End)
	args.Set("query", logsQL(f)+" "+cond+" | stats "+pipe)
	return readLines(ctx, c, args, convert)
}

// statsRow reads one row of a stats answer, its time from timeField.
func statsRow(line map[string]string, timeField string) (id string, hits int64, ts time.Time, err error) {
	if id = line[PatternField]; id == "" {
		return "", 0, time.Time{}, errors.New("a row without a pattern")
	}
	if hits, err = strconv.ParseInt(line["hits"], 10, 64); err != nil {
		return "", 0, time.Time{}, err
	}
	ts, err = time.Parse(time.RFC3339Nano, line[timeField])
	return id, hits, ts, err
}
