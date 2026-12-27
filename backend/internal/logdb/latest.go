package logdb

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"
)

// maxLatestHosts is how many hosts a PatternLine names.
const maxLatestHosts = 20

// PatternLine is a pattern's newest line and the hosts that logged any of its lines, sorted.
type PatternLine struct {
	ID    string
	Time  time.Time
	Msg   string
	Hosts []string
}

// PatternLatest returns the newest of the lines that match f for each of the patterns ids, by ID. One without lines is
// absent. f.Limit is ignored.
func (c *Client) PatternLatest(ctx context.Context, f Filter, ids []string) ([]PatternLine, error) {
	in := patternIn(ids)
	if in == "" {
		return nil, nil
	}
	lines, err := stats(ctx, c, f, in, fmt.Sprintf(
		`by (%s) row_max(_time, _time, _msg) as latest, uniq_values("host") limit %d as hosts`, quote(PatternField), maxLatestHosts),
		func(row map[string]string) (PatternLine, error) {
			// Both are JSON within a string.
			var latest struct {
				Time time.Time `json:"_time"`
				Msg  string    `json:"_msg"`
			}
			if err := json.Unmarshal([]byte(row["latest"]), &latest); err != nil {
				return PatternLine{}, err
			}
			l := PatternLine{ID: row[PatternField], Time: latest.Time, Msg: latest.Msg}
			err := json.Unmarshal([]byte(row["hosts"]), &l.Hosts)
			slices.Sort(l.Hosts)
			return l, err
		})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(lines, func(a, b PatternLine) int { return cmp.Compare(a.ID, b.ID) })
	return lines, nil
}
