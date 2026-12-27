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

// PatternCount is how many lines have a pattern, and the oldest and the newest one's time.
type PatternCount struct {
	ID          string
	Count       int64
	First, Last time.Time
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
		"by ("+quote(PatternField)+") count() as hits, min(_time) as first, max(_time) as last",
		func(line map[string]string) (PatternCount, error) {
			id, hits, last, err := statsRow(line, "last")
			if err != nil {
				return PatternCount{}, err
			}
			first, err := time.Parse(time.RFC3339Nano, line["first"])
			return PatternCount{ID: id, Count: hits, First: first, Last: last}, err
		})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(counts, func(a, b PatternCount) int { return cmp.Compare(a.ID, b.ID) })
	return counts, nil
}

// PatternHits counts the lines that match f and have one of the patterns ids, per id and step, by ID and then Time.
// Steps are aligned to f.Start: each begins a whole number of steps after it. One without lines is absent. f.Limit is
// ignored.
func (c *Client) PatternHits(ctx context.Context, f Filter, ids []string, step time.Duration) ([]PatternBucket, error) {
	if step <= 0 {
		return nil, fmt.Errorf("log store: step %s is not above 0", step)
	}
	in := patternIn(ids)
	if in == "" {
		return nil, nil
	}
	buckets, err := stats(ctx, c, f, in,
		fmt.Sprintf("by (%s, _time:%dns offset %dns) count() as hits", quote(PatternField), step, stepOffset(f.Start, step)),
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

// stepOffset is the offset that makes one of the store's steps begin at start. Without one they are aligned to the unix
// epoch, and an offset moves them back, not forward (measured on v1.56): so what start lacks to the next whole step.
func stepOffset(start time.Time, step time.Duration) int64 {
	if start.Before(minTime) { // as in rangeArgs
		start = minTime
	}
	past := start.UnixNano() % int64(step) // below 0 before 1970
	if past > 0 {
		past -= int64(step)
	}
	return -past
}

// timeoutArg is the time ctx has left as the store's argument, "" without a deadline. Whole milliseconds, at least one:
// the store takes 0 for its default.
func timeoutArg(ctx context.Context) string {
	deadline, ok := ctx.Deadline()
	if !ok {
		return ""
	}
	return strconv.FormatInt(max(time.Until(deadline).Milliseconds(), 1), 10) + "ms"
}

// stats runs the stats pipe over the lines that match f and cond. No limit argument: it would cut the result's rows.
// The timeout argument only lowers the store's own limit, -search.maxQueryDuration (default 30 s): a scan that may take
// longer needs that flag raised.
func stats[T any](ctx context.Context, c *Client, f Filter, cond, pipe string, convert func(map[string]string) (T, error)) ([]T, error) {
	if err := checkFields(f); err != nil {
		return nil, err
	}
	args := rangeArgs(f.Start, f.End)
	args.Set("query", logsQL(f)+" "+cond+" | stats "+pipe)
	if t := timeoutArg(ctx); t != "" {
		args.Set("timeout", t)
	}
	return readLines(ctx, &Client{base: c.base, hc: c.statsHC}, args, convert)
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
