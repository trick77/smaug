package httpapi

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/trick77/ship/kit/httpx"

	"github.com/trick77/smaug/internal/logdb"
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
	// maxStateBody is far above any body of the state route.
	maxStateBody = 1 << 10
)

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
}

// problemPage is GET /api/v1/problems' answer. Its lists are never null.
type problemPage struct {
	// New are all that wait for a decision, errors first, then the latest.
	New []*problemRow `json:"new"`
	// Known go on: only those with lines in problemRange, most lines first.
	Known []*problemRow `json:"known"`
	// NoLevel have lines in problemRange too, the latest first. Nobody knows whether they are errors.
	NoLevel []*problemRow `json:"noLevel"`
	// Ignored are all, the latest first.
	Ignored []*problemRow `json:"ignored"`
	// Asked is the one named by the parameter id, whatever its state; null without it or when there is none.
	Asked *problemRow `json:"asked"`
	// Truncated says that a list was cut.
	Truncated bool `json:"truncated"`
}

// getProblems lists what the apps log at warn and error and what the owner made of it.
func (a *api) getProblems(w http.ResponseWriter, r *http.Request) {
	if a.d.PatternCounts == nil || a.d.PatternHits == nil || a.d.PatternLatest == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "no log store")
		return
	}
	now := a.d.Now()
	f := logdb.Filter{Start: now.Add(-problemRange), End: now}
	counts, err := a.patternCounts(r.Context(), f)
	if err != nil {
		a.logStoreDown(w, r, err)
		return
	}
	page, rows, err := a.problems(r.Context(), counts, r.URL.Query().Get("id"))
	if err != nil {
		failed(w, r, err)
		return
	}
	if err := a.addLines(r.Context(), f, rows); err != nil {
		a.logStoreDown(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, page)
}

// problems sorts the patterns into the page's lists, still without what the log store knows but counts. rows is every
// row on the page, once.
func (a *api) problems(ctx context.Context, counts map[string]logdb.PatternCount, asked string) (page problemPage,
	rows map[string]*problemRow, err error,
) {
	fresh, err := a.d.Store.NewProblems(ctx)
	if err != nil {
		return page, nil, err
	}
	ignored, err := a.d.Store.MutedPatterns(ctx)
	if err != nil {
		return page, nil, err
	}
	ids := make([]string, 0, len(counts))
	for id := range counts {
		ids = append(ids, id)
	}
	counted, err := a.d.Store.Patterns(ctx, ids)
	if err != nil {
		return page, nil, err
	}
	var known, noLevel []store.Pattern
	for _, p := range counted {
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
			out[i] = newProblemRow(p, counts[p.ID].Count)
			rows[p.ID] = out[i]
		}
		return out
	}
	page.New, page.Known = list(fresh, maxPatternRows), list(known, maxPatternRows)
	page.NoLevel, page.Ignored = list(noLevel, maxNoLevel), list(ignored, store.MaxMutedPatterns)
	if asked == "" {
		return page, rows, nil
	}
	if page.Asked = rows[asked]; page.Asked == nil {
		ps, err := a.d.Store.Patterns(ctx, []string{asked})
		if err != nil {
			return page, nil, err
		}
		if len(ps) > 0 {
			page.Asked = newProblemRow(ps[0], counts[asked].Count)
			rows[asked] = page.Asked
		}
	}
	return page, rows, nil
}

func newProblemRow(p store.Pattern, count int64) *problemRow {
	row := &problemRow{ID: p.ID, State: p.State(), App: p.App, Hosts: []string{}, Level: p.Level, Template: p.Template,
		Since: logTime(p.FirstSeen), Count: count}
	if p.ReturnedAt != nil {
		row.Since = logTime(*p.ReturnedAt)
	}
	if p.DoneAt != nil {
		at := logTime(*p.DoneAt)
		row.DoneAt = &at
	}
	return row
}

// addLines fills in what f's log store knows of the rows: their hits in f's range and their newest line.
func (a *api) addLines(ctx context.Context, f logdb.Filter, rows map[string]*problemRow) error {
	ids := make([]string, 0, len(rows))
	for id := range rows {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	ctx, cancel := context.WithTimeout(ctx, a.d.LogQueryTimeout)
	defer cancel()
	long := logdb.Filter{Start: f.End.Add(-problemLineRange), End: f.End}
	for chunk := range slices.Chunk(ids, maxPatternRows) { // see there
		err := a.eachHit(ctx, f, chunk, problemRange/problemSlots, problemSlots, func(id string, slot int, n int64) {
			rows[id].Hits[slot] += n
		})
		if err != nil {
			return err
		}
		latest, err := a.d.PatternLatest(ctx, long, chunk)
		if err != nil {
			return err
		}
		for _, l := range latest {
			row, ok := rows[l.ID]
			if !ok {
				continue
			}
			msg, at := []rune(l.Msg), logTime(l.Time)
			if len(msg) > maxProblemLine {
				msg = append(msg[:maxProblemLine-1], '…')
			}
			line := string(msg)
			row.Line, row.LastSeen, row.Hosts = &line, &at, l.Hosts
		}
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

// putProblemState sets what the owner made of a pattern.
func (a *api) putProblemState(w http.ResponseWriter, r *http.Request) {
	if a.d.Patterns == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "no log store")
		return
	}
	var in struct {
		State store.PatternState `json:"state"`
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
	err := a.d.Patterns.SetState(r.Context(), r.PathValue("id"), in.State)
	switch {
	case errors.Is(err, store.ErrNoPattern):
		httpx.WriteError(w, http.StatusNotFound, "no such problem")
	case errors.Is(err, store.ErrTooManyMuted):
		httpx.WriteError(w, http.StatusConflict, fmt.Sprintf("at most %d problems can be ignored", store.MaxMutedPatterns))
	case err != nil:
		failed(w, r, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
