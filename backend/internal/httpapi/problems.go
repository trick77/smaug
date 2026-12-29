package httpapi

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/trick77/ship/kit/httpx"
	"github.com/trick77/ship/kit/logging"

	"github.com/trick77/smaug/internal/logdb"
	"github.com/trick77/smaug/internal/pattern"
	"github.com/trick77/smaug/internal/store"
)

const (
	// problemRange is how far back a problem's lines are counted, in problemSlots steps.
	problemRange = 24 * time.Hour
	problemSlots = 48
	// problemLineRange is how far back a problem's newest line is looked for.
	problemLineRange = 7 * 24 * time.Hour
	// maxProblemLine is how much of that line the answer has, in characters.
	maxProblemLine = 1000
	// maxNoLevel is how many patterns without a level the answer has: a proxy's access log alone makes hundreds.
	maxNoLevel = 100
	// problemLinesTimeout ends the reads of the log store, all together: the lists stand in SQLite and must not wait long
	// for them.
	problemLinesTimeout = 10 * time.Second
	// maxStateBody is far above any body of the state route.
	maxStateBody = 1 << 10
)

// tooManyIgnored answers store.ErrTooManyMuted.
var tooManyIgnored = fmt.Sprintf("at most %d problems can be ignored", store.MaxMutedPatterns)

// problemRow is one entry of a problemPage.
type problemRow struct {
	ID       string             `json:"id"`
	State    store.PatternState `json:"state"`
	App      string             `json:"app"`
	Hosts    []string           `json:"hosts"`
	Level    string             `json:"level"` // "" without a known one
	Template string             `json:"template"`
	// Line is the newest line, cut to maxProblemLine; null without one in problemLineRange. LastSeen is its time.
	Line     *string `json:"line"`
	LastSeen *string `json:"lastSeen"`
	// Since is when it began: with its first line, or when it came back.
	Since string `json:"since"`
	// DoneAt is when it was called done; null when never, or when something else was decided since.
	DoneAt *string             `json:"doneAt"`
	Count  int64               `json:"count"` // lines in problemRange
	Hits   [problemSlots]int64 `json:"hits"`  // the same over time, oldest first
	// Group says that similar problems are merged into this one, Members how many. Their lines are its own here.
	Group   bool `json:"group"`
	Members int  `json:"members"`
	// Cut says that Template's last word is only where the message was cut off: a grouping cannot name it.
	Cut bool `json:"cut"`
}

// problemPage is GET /api/v1/problems' answer. Its lists are never null.
type problemPage struct {
	// New are all that wait for a decision, errors first, then the latest.
	New []*problemRow `json:"new"`
	// Known go on: only those with lines in problemRange, most lines first, uncounted the latest.
	Known []*problemRow `json:"known"`
	// NoLevel have lines in problemRange too, the latest first. Nobody knows whether they are errors.
	NoLevel []*problemRow `json:"noLevel"`
	// Ignored are all, the latest first.
	Ignored []*problemRow `json:"ignored"`
	// Groups are all groups whatever their state, by app and rule, never cut. One that is in another list too is the same
	// row; one that is only here has no hits.
	Groups []*problemRow `json:"groups"`
	// AskedID is the parameter id. Asked is the problem of that id, whatever its state, or the group it is merged into;
	// null without the parameter or when there is none.
	AskedID string      `json:"askedId"`
	Asked   *problemRow `json:"asked"`
	// Truncated says that a list was cut.
	Truncated bool `json:"truncated"`
	// Incomplete says that the log store was too slow or failed: some rows lack their line, hosts and hits.
	Incomplete bool `json:"incomplete"`
	// Uncounted says that not even the counts came: every count is 0, and the lists go by what SQLite knows.
	Uncounted bool `json:"uncounted"`
}

// ids is every row's, once: listed in the order they matter in, groupsOnly those in no list but Groups.
func (p *problemPage) ids() (listed, groupsOnly []string) {
	seen := map[string]bool{}
	unseen := func(lists ...[]*problemRow) (ids []string) {
		for _, row := range slices.Concat(lists...) {
			if row != nil && !seen[row.ID] {
				seen[row.ID] = true
				ids = append(ids, row.ID)
			}
		}
		return ids
	}
	listed = unseen(p.New, []*problemRow{p.Asked}, p.Known, p.NoLevel, p.Ignored)
	return listed, unseen(p.Groups)
}

// getProblems lists what the apps log at warn and error and what the owner made of it.
func (a *api) getProblems(w http.ResponseWriter, r *http.Request) {
	if a.d.PatternCounts == nil || a.d.PatternHits == nil || a.d.PatternLatest == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "no log store")
		return
	}
	now := a.d.Now()
	f := logdb.Filter{Start: now.Add(-problemRange), End: now}
	ctx, cancel := context.WithTimeout(r.Context(), min(a.d.LogQueryTimeout, problemLinesTimeout))
	defer cancel()
	// Nobody could decide on anything without the lists: they are answered in any case.
	list, countErr := a.patternCounts(ctx, f)
	if countErr != nil {
		if r.Context().Err() != nil {
			a.logStoreDown(w, r, countErr)
			return
		}
		a.d.Log.WarnContext(r.Context(), "lines of the problems not counted", logging.Err(countErr))
	}
	g, err := a.groups(r.Context())
	if err != nil {
		failed(w, r, err)
		return
	}
	var counts map[string]logdb.PatternCount // nil when not counted
	if countErr == nil {
		counts = logdb.FoldCounts(list, g.groupOf)
	}
	page, rows, err := a.problems(r.Context(), counts, f.Start, g, r.URL.Query().Get("id"))
	if err != nil {
		failed(w, r, err)
		return
	}
	if countErr != nil {
		page.Incomplete, page.Uncounted = true, true
	} else if err := a.addLines(ctx, f, &page, g, rows); err != nil {
		a.d.Log.WarnContext(r.Context(), "lines of the problems not read", logging.Err(err))
		page.Incomplete = true
	}
	httpx.WriteJSON(w, http.StatusOK, page)
}

// problems sorts the patterns into the page's lists, still without what the log store knows but counts. With nil
// counts the patterns' own last lines say which have lines since a time. rows is every row on the page, once. Asked for a
// member of a group, as links from before the grouping do, it has the group.
func (a *api) problems(ctx context.Context, counts map[string]logdb.PatternCount, since time.Time, g groups, asked string) (
	page problemPage, rows map[string]*problemRow, err error,
) {
	page.AskedID, asked = asked, g.owner(asked)
	fresh, err := a.d.Store.NewProblems(ctx)
	if err != nil {
		return page, nil, err
	}
	ignored, err := a.d.Store.MutedPatterns(ctx)
	if err != nil {
		return page, nil, err
	}
	var logged []store.Pattern
	if counts == nil {
		logged, err = a.d.Store.PatternsWithLinesSince(ctx, since)
	} else {
		logged, err = a.d.Store.Patterns(ctx, slices.Collect(maps.Keys(counts)))
	}
	if err != nil {
		return page, nil, err
	}
	var known, noLevel []store.Pattern
	for _, p := range logged {
		switch state := p.State(); {
		case state != store.StateNew && state != store.StateKnown:
		case p.Problem():
			if state == store.StateKnown {
				known = append(known, p)
			}
		case p.Level == "":
			noLevel = append(noLevel, p)
		}
	}
	slices.SortFunc(known, func(a, b store.Pattern) int {
		if counts == nil {
			return cmp.Or(b.LastLineAt.Compare(a.LastLineAt), cmp.Compare(a.ID, b.ID))
		}
		return cmp.Or(cmp.Compare(counts[b.ID].Count, counts[a.ID].Count), cmp.Compare(a.ID, b.ID))
	})
	slices.SortFunc(noLevel, func(a, b store.Pattern) int {
		return cmp.Or(b.FirstSeen.Compare(a.FirstSeen), cmp.Compare(a.ID, b.ID))
	})
	slices.SortFunc(ignored, func(a, b store.Pattern) int {
		return cmp.Or(b.MutedAt.Compare(*a.MutedAt), cmp.Compare(a.ID, b.ID))
	})

	rows = map[string]*problemRow{}
	list := func(ps []store.Pattern, limit int) []*problemRow {
		if len(ps) > limit {
			ps, page.Truncated = ps[:limit], true
		}
		out := make([]*problemRow, len(ps))
		for i, p := range ps {
			out[i] = newProblemRow(p, counts[p.ID].Count, len(g.members[p.ID]))
			rows[p.ID] = out[i]
		}
		return out
	}
	page.New, page.Known = list(fresh, maxPatternRows), list(known, maxPatternRows)
	page.NoLevel, page.Ignored = list(noLevel, maxNoLevel), list(ignored, store.MaxMutedPatterns)
	if page.Asked = rows[asked]; page.Asked == nil && asked != "" {
		ps, err := a.d.Store.Patterns(ctx, []string{asked})
		if err != nil {
			return page, nil, err
		}
		if len(ps) > 0 {
			page.Asked = newProblemRow(ps[0], counts[asked].Count, len(g.members[asked]))
			rows[asked] = page.Asked
		}
	}
	all, err := a.d.Store.Groups(ctx)
	if err != nil {
		return page, nil, err
	}
	page.Groups = make([]*problemRow, len(all))
	for i, p := range all {
		if rows[p.ID] == nil {
			rows[p.ID] = newProblemRow(p, counts[p.ID].Count, len(g.members[p.ID]))
		}
		page.Groups[i] = rows[p.ID]
	}
	return page, rows, nil
}

func newProblemRow(p store.Pattern, count int64, members int) *problemRow {
	row := &problemRow{ID: p.ID, State: p.State(), App: p.App, Hosts: []string{}, Level: p.Level, Template: p.Template,
		Since: logTime(p.FirstSeen), Count: count, Group: p.GroupedAt != nil, Members: members,
		Cut: pattern.Cut(p.Template)}
	if p.ReturnedAt != nil {
		row.Since = logTime(*p.ReturnedAt)
	}
	if p.DoneAt != nil {
		at := logTime(*p.DoneAt)
		row.DoneAt = &at
	}
	return row
}

// addLines fills in what the log store knows of the page's rows: their hits in f's range and their newest line, for a
// group those of its members too. Rows only in Groups come last and get no hits: nobody shows them, and each has up to
// maxGroupPatterns ids. On an error the first rows may have theirs.
func (a *api) addLines(ctx context.Context, f logdb.Filter, page *problemPage, g groups, rows map[string]*problemRow) error {
	listed, groupsOnly := page.ids()
	newest := map[string]time.Time{}                                     // by row
	for chunk := range slices.Chunk(g.lineIDs(listed), maxPatternRows) { // see there
		err := a.eachHit(ctx, f, chunk, problemRange/problemSlots, problemSlots, func(id string, slot int, n int64) {
			if row := rows[g.owner(id)]; row != nil { // none when the group ended while the lists were read
				row.Hits[slot] += n
			}
		})
		if err != nil {
			return err
		}
		if err := a.addNewest(ctx, f.End, chunk, g, rows, newest); err != nil {
			return err
		}
	}
	for chunk := range slices.Chunk(g.lineIDs(groupsOnly), maxPatternRows) {
		if err := a.addNewest(ctx, f.End, chunk, g, rows, newest); err != nil {
			return err
		}
	}
	return nil
}

// addNewest fills in the newest line before end and the hosts, by the lines stored under ids. newest has the time of each
// row's line so far: a group's ids may come in several calls.
func (a *api) addNewest(ctx context.Context, end time.Time, ids []string, g groups, rows map[string]*problemRow,
	newest map[string]time.Time,
) error {
	latest, err := a.d.PatternLatest(ctx, logdb.Filter{Start: end.Add(-problemLineRange), End: end}, ids)
	if err != nil {
		return err
	}
	for _, l := range latest {
		id := g.owner(l.ID)
		row, ok := rows[id]
		if !ok {
			continue
		}
		row.Hosts = append(row.Hosts, l.Hosts...)
		slices.Sort(row.Hosts)
		row.Hosts = slices.Compact(row.Hosts)
		if row.Line != nil && !l.Time.After(newest[id]) {
			continue
		}
		newest[id] = l.Time
		msg, at := []rune(l.Msg), logTime(l.Time)
		if len(msg) > maxProblemLine {
			msg = append(msg[:maxProblemLine-1], '…')
		}
		line := string(msg)
		row.Line, row.LastSeen = &line, &at
	}
	return nil
}

// countProblems is how many problems wait for a decision. The UI asks on every page: no read of the log store.
func (a *api) countProblems(w http.ResponseWriter, r *http.Request) {
	n, err := a.d.Store.CountNewProblems(r.Context())
	if err != nil {
		failed(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]int{"new": n})
}

// problemAnswer is GET /api/v1/problems/{id}'s answer: what a problemRow has without the log store.
type problemAnswer struct {
	ID       string             `json:"id"`
	State    store.PatternState `json:"state"`
	App      string             `json:"app"`
	Level    string             `json:"level"` // "" without a known one
	Template string             `json:"template"`
	Cut      bool               `json:"cut"`
	Group    bool               `json:"group"`
	// Groupable is false for the overflow pattern: its lines have nothing in common, a grouping refuses it.
	Groupable bool `json:"groupable"`
}

// getProblem answers the problem of a pattern id, for a member of a group the group. No read of the log store.
func (a *api) getProblem(w http.ResponseWriter, r *http.Request) {
	ps, err := a.d.Store.Patterns(r.Context(), []string{r.PathValue("id")})
	if err == nil && len(ps) > 0 && ps[0].MergedInto != "" {
		ps, err = a.d.Store.Patterns(r.Context(), []string{ps[0].MergedInto})
	}
	if err != nil {
		failed(w, r, err)
		return
	}
	if len(ps) == 0 {
		httpx.WriteError(w, http.StatusNotFound, "no such problem")
		return
	}
	p := ps[0]
	httpx.WriteJSON(w, http.StatusOK, problemAnswer{ID: p.ID, State: p.State(), App: p.App, Level: p.Level,
		Template: p.Template, Cut: pattern.Cut(p.Template), Group: p.GroupedAt != nil,
		Groupable: p.ID != pattern.Overflow(p.App)})
}

// putProblemState sets what the owner made of a pattern.
func (a *api) putProblemState(w http.ResponseWriter, r *http.Request) {
	if a.d.Patterns == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "no log store")
		return
	}
	var in struct {
		State store.PatternState `json:"state"`
		// Both with the state new only: when it had been done and when it came back, as a row's doneAt and since have it.
		// They restore what a decision taken back had cleared.
		DoneAt     *time.Time `json:"doneAt"`
		ReturnedAt *time.Time `json:"returnedAt"`
	}
	if !httpx.DecodeJSONWith(w, r, &in, maxStateBody, httpx.DecodeOptions{Strict: true}) {
		return
	}
	switch in.State {
	case store.StateNew, store.StateKnown, store.StateDone, store.StateIgnored:
	default:
		httpx.WriteError(w, http.StatusBadRequest, "state must be new, known, done or ignored")
		return
	}
	set := func() error { return a.d.Patterns.SetState(r.Context(), r.PathValue("id"), in.State) }
	if in.DoneAt != nil || in.ReturnedAt != nil {
		if in.State != store.StateNew || in.DoneAt == nil || in.ReturnedAt == nil || in.ReturnedAt.Before(*in.DoneAt) ||
			in.ReturnedAt.After(a.d.Now()) || in.DoneAt.Unix() <= 0 {
			httpx.WriteError(w, http.StatusBadRequest, "doneAt and a later returnedAt go together, with the state new")
			return
		}
		set = func() error {
			return a.d.Patterns.RestoreReturned(r.Context(), r.PathValue("id"), *in.DoneAt, *in.ReturnedAt)
		}
	}
	err := set()
	switch {
	case errors.Is(err, store.ErrNoPattern):
		httpx.WriteError(w, http.StatusNotFound, "no such problem")
	case errors.Is(err, store.ErrTooManyMuted):
		httpx.WriteError(w, http.StatusConflict, tooManyIgnored)
	case err != nil:
		failed(w, r, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
