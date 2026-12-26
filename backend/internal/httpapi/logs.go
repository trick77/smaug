package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/trick77/ship/kit/httpx"
	"github.com/trick77/ship/kit/logging"

	"github.com/trick77/smaug/internal/agentwire"
	"github.com/trick77/smaug/internal/logdb"
)

const (
	// logPageSize is how many lines a page has, more only when its oldest timestamp has more.
	logPageSize = 200
	// maxSameTime is how many lines of one timestamp a page takes.
	maxSameTime = 1000
	// These bound the query a request makes the log store run. It refuses one above 16 KiB, and an escaped byte takes
	// up to 4: maxExactBytes is for host, container and the field filters' names and values together.
	maxSearchBytes  = 512
	maxSearchTerms  = 16
	maxFieldFilters = 16
	maxExactBytes   = 3 << 10
	// defaultLogQueryTimeout is Deps.LogQueryTimeout when unset.
	defaultLogQueryTimeout = 30 * time.Second
)

// logLine is one line of a logPage.
type logLine struct {
	Time   string            `json:"time"`
	Msg    string            `json:"msg"`
	Level  string            `json:"level"` // "" without a known one
	Fields map[string]string `json:"fields"`
}

// logPage is GET /api/v1/logs' answer, newest line first.
type logPage struct {
	Lines []logLine `json:"lines"`
	// Next is the "before" of the next page, nil on the last one.
	Next *string `json:"next"`
	// Truncated says that lines are missing: more than maxSameTime share the page's oldest timestamp.
	Truncated bool `json:"truncated"`
}

// logFacets is GET /api/v1/logs/facets' answer: who logged in the range.
type logFacets struct {
	Hosts      []string `json:"hosts"`
	Containers []string `json:"containers"`
}

func (a *api) getLogs(w http.ResponseWriter, r *http.Request) {
	if a.d.QueryLogs == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "no log store")
		return
	}
	f, err := logFilter(r)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	recs, more, truncated, err := a.logPage(r.Context(), f)
	if err != nil {
		a.logStoreDown(w, r, err)
		return
	}
	page := logPage{Lines: make([]logLine, 0, len(recs)), Truncated: truncated}
	for _, rec := range recs {
		page.Lines = append(page.Lines, logLine{Time: logTime(rec.Time), Msg: rec.Msg,
			Level: logdb.LevelOf(rec.Fields["log.level"]).String(), Fields: rec.Fields})
	}
	if more {
		page.Next = &page.Lines[len(page.Lines)-1].Time
	}
	httpx.WriteJSON(w, http.StatusOK, page)
}

// logPage reads f's newest lines. more reports that older ones may follow, before the last one's time. For that a page
// never ends inside a timestamp: the next one, asking for strictly older lines, would skip the rest of it.
func (a *api) logPage(ctx context.Context, f logdb.Filter) (recs []logdb.Record, more, truncated bool, err error) {
	f.Limit = logPageSize
	recs, err = a.queryLogs(ctx, f)
	if err != nil || len(recs) < logPageSize {
		return recs, false, false, err
	}
	oldest := recs[len(recs)-1].Time
	f.Start, f.End, f.Limit = oldest, oldest.Add(time.Nanosecond), maxSameTime+1
	same, err := a.queryLogs(ctx, f)
	if err != nil {
		return nil, false, false, err
	}
	if len(same) > maxSameTime {
		same, truncated = same[:maxSameTime], true
	}
	newer := len(recs)
	for newer > 0 && recs[newer-1].Time.Equal(oldest) {
		newer--
	}
	if len(same) == 0 { // the store dropped them in between, by retention
		same = recs[newer:]
	}
	return append(recs[:newer:newer], same...), true, truncated, nil
}

func (a *api) queryLogs(ctx context.Context, f logdb.Filter) ([]logdb.Record, error) {
	ctx, cancel := context.WithTimeout(ctx, a.d.LogQueryTimeout)
	defer cancel()
	return a.d.QueryLogs(ctx, f)
}

func (a *api) getLogFacets(w http.ResponseWriter, r *http.Request) {
	if a.d.LogStreamValues == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "no log store")
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "malformed query string")
		return
	}
	start, end, err := logRange(q)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	values := func(field string) ([]string, error) {
		ctx, cancel := context.WithTimeout(r.Context(), a.d.LogQueryTimeout)
		defer cancel()
		v, err := a.d.LogStreamValues(ctx, field, start, end)
		return append([]string{}, v...), err // never null in the answer
	}
	var facets logFacets
	if facets.Hosts, err = values("host"); err == nil {
		facets.Containers, err = values("container")
	}
	if err != nil {
		a.logStoreDown(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, facets)
}

// logStoreDown answers 503. err stays in the hub's log: it may quote the query and the store's answer.
func (a *api) logStoreDown(w http.ResponseWriter, r *http.Request, err error) {
	a.d.Log.WarnContext(r.Context(), "logs not read", logging.Err(err))
	httpx.WriteError(w, http.StatusServiceUnavailable, "log store unavailable")
}

func logTime(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

// logFilter reads GET /api/v1/logs' parameters. Its errors are for the caller.
func logFilter(r *http.Request) (logdb.Filter, error) {
	// Not URL.Query, which drops a malformed pair: a filter lost that way shows lines nobody asked for.
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return logdb.Filter{}, errors.New("malformed query string")
	}
	f := logdb.Filter{Host: q.Get("host"), Container: q.Get("container"), Stream: q.Get("stream")}
	if f.Start, f.End, err = logRange(q); err != nil {
		return f, err
	}
	if q.Get("before") != "" {
		before, err := timeParam(q, "before")
		if err != nil {
			return f, err
		}
		if before.Before(f.Start) || before.After(f.End) {
			return f, errors.New("before is outside start and end")
		}
		f.End = before
	}
	if len(q.Get("q")) > maxSearchBytes {
		return f, fmt.Errorf("q is longer than %d bytes", maxSearchBytes)
	}
	if f.Terms = strings.Fields(q.Get("q")); len(f.Terms) > maxSearchTerms {
		return f, fmt.Errorf("q has more than %d words", maxSearchTerms)
	}
	switch f.Stream {
	case "", agentwire.StreamStdout, agentwire.StreamStderr:
	default:
		return f, errors.New("stream must be stdout or stderr")
	}
	if name := q.Get("level"); name != "" {
		var ok bool
		if f.MinLevel, ok = logdb.ParseLevel(name); !ok {
			return f, errors.New("level must be debug, info, warn or error")
		}
	}
	if f.Fields, err = fieldFilters(q["field"]); err != nil {
		return f, err
	}
	size := len(f.Host) + len(f.Container)
	for _, ff := range f.Fields {
		size += len(ff.Name) + len(ff.Value)
	}
	if size > maxExactBytes {
		return f, fmt.Errorf("host, container and field are longer than %d bytes together", maxExactBytes)
	}
	return f, nil
}

// fieldFilters reads the "field" parameters, each name=value.
func fieldFilters(params []string) ([]logdb.FieldFilter, error) {
	if len(params) > maxFieldFilters {
		return nil, fmt.Errorf("more than %d field filters", maxFieldFilters)
	}
	var out []logdb.FieldFilter
	for _, p := range params {
		name, value, ok := strings.Cut(p, "=")
		if !ok || name == "" {
			return nil, errors.New("field must be name=value")
		}
		if !logdb.Filterable(name) {
			return nil, fmt.Errorf("cannot filter by field %q", name)
		}
		out = append(out, logdb.FieldFilter{Name: name, Value: value})
	}
	return out, nil
}

// logRange reads the required parameters start and end.
func logRange(q url.Values) (start, end time.Time, err error) {
	if start, err = timeParam(q, "start"); err != nil {
		return start, end, err
	}
	if end, err = timeParam(q, "end"); err != nil {
		return start, end, err
	}
	if !start.Before(end) {
		return start, end, errors.New("start must be before end")
	}
	return start, end, nil
}

func timeParam(q url.Values, name string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339, q.Get(name)) // accepts a fraction too
	if err != nil {
		return t, fmt.Errorf("%s must be an RFC 3339 time", name)
	}
	return t, nil
}
