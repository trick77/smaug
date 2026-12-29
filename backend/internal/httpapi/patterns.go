package httpapi

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/trick77/ship/kit/httpx"

	"github.com/trick77/smaug/internal/logdb"
)

const (
	// maxPatternRows is how many patterns one answer has. Their ids all go into one query of the log store, which
	// refuses one above 16 KiB.
	maxPatternRows = 300
	// hitSlots is how many parts of the range a pattern's hits are counted in.
	hitSlots = 24
)

// The values of GET /api/v1/patterns' parameter "show".
const (
	showAll   = "all"
	showNew   = "new"
	showMuted = "muted"
)

// patternRow is one pattern of a patternPage.
type patternRow struct {
	ID       string `json:"id"`
	App      string `json:"app"`
	Raw      bool   `json:"raw"`
	Level    string `json:"level"` // "" without a known one
	Template string `json:"template"`
	// FirstSeen is the hub's clock, LastSeen the newest line's own time: null without a line in the range.
	FirstSeen string          `json:"firstSeen"`
	LastSeen  *string         `json:"lastSeen"`
	Count     int64           `json:"count"`
	New       bool            `json:"new"` // first seen in the range
	Muted     bool            `json:"muted"`
	Hits      [hitSlots]int64 `json:"hits"` // Count over the range, a Step each
}

// patternPage is GET /api/v1/patterns' answer.
type patternPage struct {
	Patterns []patternRow `json:"patterns"`
	// Truncated says that more than maxPatternRows matched.
	Truncated bool `json:"truncated"`
	// What was applied, defaults filled in.
	Start string `json:"start"`
	End   string `json:"end"`
	Level string `json:"level"`
	Step  string `json:"step"`
}

// patternQuery is GET /api/v1/patterns' parameters.
type patternQuery struct {
	start, end time.Time
	app, show  string
	minLevel   logdb.Level
}

// readPatternQuery reads the parameters. Its errors are for the caller.
func readPatternQuery(r *http.Request, now time.Time) (patternQuery, error) {
	q, err := url.ParseQuery(r.URL.RawQuery) // not URL.Query, see logFilter
	if err != nil {
		return patternQuery{}, errors.New("malformed query string")
	}
	pq := patternQuery{app: q.Get("app"), show: cmp.Or(q.Get("show"), showAll)}
	// Up to now, not a day ahead: the day would take up most of the slots.
	if pq.start, pq.end, err = logRange(q, now, 0); err != nil {
		return pq, err
	}
	if pq.minLevel, err = levelParam(q.Get("level")); err != nil {
		return pq, err
	}
	switch pq.show {
	case showAll, showNew, showMuted:
	default:
		return pq, errors.New("show must be all, new or muted")
	}
	if 2*len(pq.app) > maxExactBytes {
		return pq, fmt.Errorf("app is longer than %d bytes", maxExactBytes/2)
	}
	return pq, nil
}

// getPatterns lists the patterns with lines in a range, or the muted ones.
func (a *api) getPatterns(w http.ResponseWriter, r *http.Request) {
	if a.d.PatternCounts == nil || a.d.PatternHits == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "no log store")
		return
	}
	pq, err := readPatternQuery(r, a.d.Now())
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Without the app: a pattern's is not always what its lines hold, see ingest's one-off containers.
	f := logdb.Filter{Start: pq.start, End: pq.end}
	counts, err := a.patternCounts(r.Context(), f)
	if err != nil {
		a.logStoreDown(w, r, err)
		return
	}
	rows, err := a.patternRows(r.Context(), pq, logdb.FoldCounts(counts, nil)) // each stored id for itself, grouped or not
	if err != nil {
		failed(w, r, err)
		return
	}
	step := max(pq.end.Sub(pq.start)/hitSlots, 1)
	page := patternPage{Patterns: rows, Start: logTime(pq.start), End: logTime(pq.end), Level: levelName(pq.minLevel),
		Step: step.String()}
	if len(rows) > maxPatternRows {
		page.Patterns, page.Truncated = rows[:maxPatternRows], true
	}
	if err := a.addHits(r.Context(), f, page.Patterns, step); err != nil {
		a.logStoreDown(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, page)
}

func (a *api) patternCounts(ctx context.Context, f logdb.Filter) ([]logdb.PatternCount, error) {
	ctx, cancel := context.WithTimeout(ctx, a.d.LogQueryTimeout)
	defer cancel()
	return a.d.PatternCounts(ctx, f)
}

// patternRows is every pattern pq asks for, in the answer's order, without hits, never nil. An id without a row in
// the database is left out. A member of a group is muted when the group is.
func (a *api) patternRows(ctx context.Context, pq patternQuery, counts map[string]logdb.PatternCount) ([]patternRow, error) {
	list, err := a.d.Store.MutedPatterns(ctx)
	if err != nil {
		return nil, err
	}
	muted := make(map[string]bool, len(list))
	for _, p := range list {
		muted[p.ID] = true
	}
	var ids []string
	if pq.show == showMuted { // those without lines in the range too
		g, err := a.groups(ctx)
		if err != nil {
			return nil, err
		}
		for id := range muted {
			ids = append(append(ids, id), g.members[id]...)
		}
	} else {
		for id := range counts {
			ids = append(ids, id)
		}
	}
	ps, err := a.d.Store.Patterns(ctx, ids)
	if err != nil {
		return nil, err
	}
	rows := []patternRow{}
	for _, p := range ps {
		count, found := counts[p.ID]
		row := patternRow{ID: p.ID, App: p.App, Raw: p.Raw, Level: p.Level, Template: p.Template,
			FirstSeen: logTime(p.FirstSeen), Count: count.Count, Muted: muted[cmp.Or(p.MergedInto, p.ID)],
			New: !p.FirstSeen.Before(pq.start) && p.FirstSeen.Before(pq.end)}
		if found {
			last := logTime(count.Last)
			row.LastSeen = &last
		}
		if pq.wants(row) {
			rows = append(rows, row)
		}
	}
	slices.SortFunc(rows, func(a, b patternRow) int {
		if a.New != b.New {
			if a.New {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Template, b.Template), cmp.Compare(a.ID, b.ID))
	})
	return rows, nil
}

// wants reports whether the pattern belongs in the answer.
func (pq patternQuery) wants(p patternRow) bool {
	if pq.app != "" && p.App != pq.app {
		return false
	}
	if pq.show == showMuted { // whatever its level: this is the list to unmute from
		return true
	}
	if pq.show == showNew && (!p.New || p.Muted) {
		return false
	}
	// One without a level shows at every level, unlike in the log search: a foreign container's errors may name
	// none the hub can read and must not go under.
	return p.Level == "" || logdb.LevelOf(p.Level) >= pq.minLevel
}

// addHits fills in the rows' Hits.
func (a *api) addHits(ctx context.Context, f logdb.Filter, rows []patternRow, step time.Duration) error {
	if len(rows) == 0 {
		return nil
	}
	ids, at := make([]string, len(rows)), make(map[string]int, len(rows))
	for i, p := range rows {
		ids[i], at[p.ID] = p.ID, i
	}
	ctx, cancel := context.WithTimeout(ctx, a.d.LogQueryTimeout)
	defer cancel()
	return a.eachHit(ctx, f, ids, step, hitSlots, func(id string, slot int, n int64) { rows[at[id]].Hits[slot] += n })
}

// eachHit counts the lines of the patterns ids in the slots of f's range, step long each, and calls add for each count.
func (a *api) eachHit(ctx context.Context, f logdb.Filter, ids []string, step time.Duration, slots int,
	add func(id string, slot int, n int64),
) error {
	buckets, err := a.d.PatternHits(ctx, f, ids, step)
	if err != nil {
		return err
	}
	asked := make(map[string]bool, len(ids))
	for _, id := range ids {
		asked[id] = true
	}
	for _, b := range buckets {
		if !asked[b.ID] {
			continue
		}
		// Buckets begin at f.Start. A step is rounded down to the nanosecond: the range's rest is one bucket more.
		add(b.ID, min(max(int(b.Time.Sub(f.Start)/step), 0), slots-1), b.Count)
	}
	return nil
}
