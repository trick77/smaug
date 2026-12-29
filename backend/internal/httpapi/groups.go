package httpapi

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/trick77/ship/kit/httpx"

	"github.com/trick77/smaug/internal/pattern"
	"github.com/trick77/smaug/internal/store"
)

const (
	// maxGroupPatterns is how many pattern ids one log search names at most, see logdb.PatternRoom, and how many a
	// group's lines are looked up by.
	maxGroupPatterns = 800
	// maxGroupBody has room for the index of every word a template can have.
	maxGroupBody = 4 << 10
)

// groups is which patterns are merged into which: their stored lines keep their own ids and count for the group.
type groups struct {
	groupOf map[string]string   // by member
	members map[string][]string // by group, the latest first
}

func (a *api) groups(ctx context.Context) (groups, error) {
	list, err := a.d.Store.GroupMembers(ctx)
	if err != nil {
		return groups{}, err
	}
	g := groups{groupOf: make(map[string]string, len(list)), members: map[string][]string{}}
	for _, m := range list {
		g.groupOf[m.ID] = m.GroupID
		g.members[m.GroupID] = append(g.members[m.GroupID], m.ID)
	}
	return g, nil
}

// owner is the id a pattern's lines count for: its group's, else its own.
func (g groups) owner(id string) string { return cmp.Or(g.groupOf[id], id) }

// lineIDs is what the lines of the patterns ids are stored under: each one followed by its members, the latest first,
// at most maxGroupPatterns together.
func (g groups) lineIDs(ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, id)
		members := g.members[id]
		out = append(out, members[:min(len(members), maxGroupPatterns-1)]...)
	}
	return out
}

// groupAnswer is the answer to a POST of /api/v1/problems/{id}/group.
type groupAnswer struct {
	ID       string             `json:"id"`
	Template string             `json:"template"`
	Members  int                `json:"members"`
	State    store.PatternState `json:"state"`
}

// postProblemGroup merges the problems like this one into a group, or says what that would make.
func (a *api) postProblemGroup(w http.ResponseWriter, r *http.Request) {
	if a.d.Patterns == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "no log store")
		return
	}
	var in struct {
		// Words are the indices of the words that vary, in the problem's template split at its spaces.
		Words  []int `json:"words"`
		DryRun bool  `json:"dryRun"`
	}
	if !httpx.DecodeJSONWith(w, r, &in, maxGroupBody, httpx.DecodeOptions{Strict: true}) {
		return
	}
	group, err := a.d.Patterns.Group(r.Context(), r.PathValue("id"), in.Words, in.DryRun)
	switch {
	case errors.Is(err, pattern.ErrRule):
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, store.ErrNoPattern):
		httpx.WriteError(w, http.StatusNotFound, "no such problem")
	case errors.Is(err, pattern.ErrGroupOverlap):
		httpx.WriteError(w, http.StatusConflict, err.Error())
	case errors.Is(err, store.ErrTooManyGroups):
		httpx.WriteError(w, http.StatusConflict, fmt.Sprintf("an app can have at most %d groups", store.MaxGroupsPerApp))
	case errors.Is(err, store.ErrTooManyMuted):
		httpx.WriteError(w, http.StatusConflict, tooManyIgnored)
	case err != nil:
		failed(w, r, err)
	default:
		httpx.WriteJSON(w, http.StatusOK, groupAnswer(group))
	}
}

// deleteProblemGroup ends a group.
func (a *api) deleteProblemGroup(w http.ResponseWriter, r *http.Request) {
	if a.d.Patterns == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "no log store")
		return
	}
	err := a.d.Patterns.Ungroup(r.Context(), r.PathValue("id"))
	switch {
	case errors.Is(err, store.ErrNoGroup):
		httpx.WriteError(w, http.StatusNotFound, "no such group")
	case err != nil:
		failed(w, r, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
