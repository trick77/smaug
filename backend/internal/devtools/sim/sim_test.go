package sim

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/trick77/smaug/internal/logdb"
	"github.com/trick77/smaug/internal/meter"
	"github.com/trick77/smaug/internal/store"
)

var end = time.Date(2026, 12, 24, 14, 3, 20, 0, time.UTC)

// logs is the log store of a test.
type logs struct {
	recs []logdb.Record
	has  bool
}

// hub is an empty one with the Options to fill it: the shortest span, few lines.
func hub(t *testing.T) (*logs, Options) {
	t.Helper()
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	l := &logs{}
	return l, Options{Store: st, Now: end, Span: MinSpan, Volume: 0.1,
		Insert: func(_ context.Context, _ []string, recs []logdb.Record) error {
			l.recs = append(l.recs, recs...)
			return nil
		},
		HasLines: func(context.Context, time.Time, time.Time, string) (bool, error) { return l.has, nil }}
}

func fill(t *testing.T) (*logs, Options, []store.Pattern) {
	t.Helper()
	l, o := hub(t)
	n, err := Fill(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	if n != len(l.recs) || n == 0 {
		t.Fatalf("%d lines reported, %d stored", n, len(l.recs))
	}
	patterns, err := o.Store.AllPatterns(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return l, o, patterns
}

func TestFill_problemsInEveryState(t *testing.T) {
	_, o, patterns := fill(t)
	states, newApps := map[store.PatternState]int{}, map[string]bool{}
	returned := 0
	for _, p := range patterns {
		if !p.Problem() || p.MergedInto != "" {
			continue
		}
		states[p.State()]++
		if p.State() != store.StateNew {
			continue
		}
		newApps[p.App] = true
		if p.ReturnedAt != nil {
			returned++
		} else if p.FirstSeen.Before(end.Add(-24 * time.Hour)) {
			t.Errorf("%s: %q waits for a decision since %s", p.App, p.Template, p.FirstSeen)
		}
	}
	for _, state := range []store.PatternState{store.StateNew, store.StateKnown, store.StateDone, store.StateIgnored} {
		if states[state] == 0 {
			t.Errorf("no problem is %s: %v", state, states)
		}
	}
	if len(newApps) < 3 {
		t.Errorf("new problems of %v only", newApps)
	}
	if returned != 1 {
		t.Errorf("%d problems came back, want 1", returned)
	}
	groups, err := o.Store.Groups(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 1 || groups[0].State() != store.StateKnown {
		t.Errorf("groups: %+v, want one that is known", groups)
	}
}

func TestFill_linesAndLastLines(t *testing.T) {
	l, _, patterns := fill(t)
	last := map[string]time.Time{}
	for _, r := range l.recs {
		if r.Time.Before(end.Add(-MinSpan)) || !r.Time.Before(end) {
			t.Fatalf("line at %s outside the simulated time", r.Time)
		}
		if id := r.Fields[logdb.PatternField]; r.Time.After(last[id]) {
			last[id] = r.Time
		}
	}
	for _, p := range patterns {
		if at, ok := last[p.ID]; ok && p.LastLineAt.Unix() < at.Unix() {
			t.Errorf("%s: last line at %s, stored %s", p.Template, at, p.LastLineAt)
		}
	}
}

func TestFill_measurements(t *testing.T) {
	l, o, _ := fill(t)
	samples, err := o.Store.StatSamples(t.Context(), end.Add(-MinSpan-meter.Interval), end)
	if err != nil {
		t.Fatal(err)
	}
	if want := int(MinSpan/meter.Interval) + 1; len(samples) != want { // the first and the last are partial
		t.Errorf("%d samples, want %d", len(samples), want)
	}
	var lines, delays, size int64
	for _, s := range samples {
		lines += s.Lines
		for _, n := range s.DelayCounts {
			delays += n
		}
		if s.StoreBytes == nil || *s.StoreBytes < size {
			t.Fatalf("size at %s: %v after %d", s.Time, s.StoreBytes, size)
		}
		size = *s.StoreBytes
	}
	if want := int64(len(l.recs)); lines != want || delays != want {
		t.Errorf("%d lines and %d delays measured, want %d", lines, delays, want)
	}
}

func TestFill_hostsReport(t *testing.T) {
	_, o, _ := fill(t)
	hosts, err := o.Store.Hosts(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(hosts) != len(cast) {
		t.Fatalf("%d hosts, want %d", len(hosts), len(cast))
	}
	for _, h := range hosts {
		if h.LastSeen == nil || h.LastSeen.Unix() != end.Unix() || len(h.Containers) == 0 {
			t.Errorf("%s: last seen %v with %d containers", h.Name, h.LastSeen, len(h.Containers))
		}
	}
}

func TestFill_sameClockSameData(t *testing.T) {
	a, _, patternsA := fill(t)
	b, _, patternsB := fill(t)
	if !reflect.DeepEqual(a.recs, b.recs) {
		t.Error("the lines differ")
	}
	if !reflect.DeepEqual(patternsA, patternsB) {
		t.Error("the problems differ")
	}
}

func TestFill_refusesAHubInUse(t *testing.T) {
	for name, use := range map[string]func(*logs, Options) error{
		"host": func(_ *logs, o Options) error {
			return o.Store.AddHost(t.Context(), "real", []byte("hash"), end)
		},
		"lines": func(l *logs, _ Options) error { l.has = true; return nil },
	} {
		t.Run(name, func(t *testing.T) {
			l, o := hub(t)
			if err := use(l, o); err != nil {
				t.Fatal(err)
			}
			before := state(t, o)
			if _, err := Fill(t.Context(), o); !errors.Is(err, ErrNotEmpty) {
				t.Fatalf("err = %v, want ErrNotEmpty", err)
			}
			if after := state(t, o); after != before || len(l.recs) > 0 {
				t.Errorf("changed from %s to %s, %d lines", before, after, len(l.recs))
			}
		})
	}
}

// state is what the database holds of all that Fill writes.
func state(t *testing.T, o Options) string {
	t.Helper()
	hosts, err := o.Store.Hosts(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	patterns, err := o.Store.AllPatterns(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	_, measured, err := o.Store.OldestStatSample(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal([]any{hosts, patterns, measured})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestFill_refusesAShortSpan(t *testing.T) {
	_, o := hub(t)
	o.Span = time.Hour
	if _, err := Fill(t.Context(), o); err == nil {
		t.Error("no error")
	}
}

func TestFill_failsWithTheLogStore(t *testing.T) {
	down := errors.New("down")
	_, o := hub(t)
	o.Insert = func(context.Context, []string, []logdb.Record) error { return down }
	if _, err := Fill(t.Context(), o); !errors.Is(err, down) {
		t.Errorf("insert: err = %v", err)
	}
	_, o = hub(t)
	o.HasLines = func(context.Context, time.Time, time.Time, string) (bool, error) { return false, down }
	if _, err := Fill(t.Context(), o); !errors.Is(err, down) {
		t.Errorf("has lines: err = %v", err)
	}
}
