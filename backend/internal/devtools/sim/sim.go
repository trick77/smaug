// Package sim fills an empty hub with weeks of invented logs, for the screenshots in the README and for looking at the
// UI without a real installation. The lines take the way an agent's do, from the batch to the log store, only the clock
// is set: what the pages show was sorted by the hub's own rules.
package sim

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/trick77/ship/kit/logging"

	"github.com/trick77/smaug/internal/agentwire"
	"github.com/trick77/smaug/internal/alert"
	"github.com/trick77/smaug/internal/enroll"
	"github.com/trick77/smaug/internal/ingest"
	"github.com/trick77/smaug/internal/logdb"
	"github.com/trick77/smaug/internal/meter"
	"github.com/trick77/smaug/internal/pattern"
	"github.com/trick77/smaug/internal/store"
)

const (
	// Span stays a day inside the log store's retention of 30 days, it drops older lines without an error.
	Span = 29 * 24 * time.Hour
	// MinSpan leaves time after alert.Learning for what the owner decides.
	MinSpan = 3 * 24 * time.Hour

	// insertLines is how many lines go to the log store at once.
	insertLines = 10000
	// lineBytes is what a stored line takes on disk (measured), for the curve of the store's size.
	lineBytes = 21
	seed      = 77
	// step is how far the clock goes at once: a problem's first line and its beginning lie no further apart.
	step    = time.Minute
	version = "demo"
)

// ErrNotEmpty is returned for a hub that has hosts or lines already.
var ErrNotEmpty = errors.New("the hub is not empty")

// Options are what Fill needs.
type Options struct {
	Store *store.Store
	// Insert and HasLines are the log store's, see logdb.Client.
	Insert   func(ctx context.Context, streamFields []string, recs []logdb.Record) error
	HasLines func(ctx context.Context, start, end time.Time, field string) (bool, error)
	// Now is when the simulated time ends, Span how long it is.
	Now  time.Time
	Span time.Duration
	// Volume multiplies the number of lines, 1 is the demo's.
	Volume float64
}

// Fill writes hosts, lines, problems with the owner's decisions and the hub's measurements, and returns how many lines.
// The same Options give the same data. It returns ErrNotEmpty, and has written nothing then, for a hub in use.
func Fill(ctx context.Context, o Options) (lines int, err error) {
	if o.Span < MinSpan {
		return 0, fmt.Errorf("span %s is shorter than %s", o.Span, MinSpan)
	}
	if err := checkEmpty(ctx, o); err != nil {
		return 0, err
	}
	f := &filler{o: o, start: o.Now.Add(-o.Span), rnd: rand.New(rand.NewPCG(seed, seed)), //nolint:gosec // no secrets, the same data each time
		found: map[*message]found{}}
	f.clock = f.start
	if f.patterns, err = pattern.NewRegistry(ctx, o.Store, func() time.Time { return f.clock }); err != nil {
		return 0, err
	}
	if err := f.enroll(ctx); err != nil {
		return 0, err
	}
	for at := f.start.Truncate(meter.Interval); at.Before(o.Now); at = at.Add(meter.Interval) {
		if err := f.interval(ctx, at); err != nil {
			return 0, err
		}
	}
	if err := f.insert(ctx); err != nil {
		return 0, err
	}
	if err := f.patterns.Flush(ctx); err != nil {
		return 0, err
	}
	return f.lines, f.hello(ctx)
}

func checkEmpty(ctx context.Context, o Options) error {
	hosts, err := o.Store.Hosts(ctx)
	if err != nil {
		return err
	}
	if len(hosts) > 0 {
		return fmt.Errorf("%w: it has %d hosts", ErrNotEmpty, len(hosts))
	}
	has, err := o.HasLines(ctx, o.Now.AddDate(-10, 0, 0), o.Now.AddDate(0, 0, 3), "")
	if err != nil {
		return err
	}
	if has {
		return fmt.Errorf("%w: the log store has lines", ErrNotEmpty)
	}
	return nil
}

// found is the pattern a message turned out to have.
type found struct{ id, template string }

type filler struct {
	o        Options
	start    time.Time
	clock    time.Time // the hub's
	rnd      *rand.Rand
	patterns *pattern.Registry
	hosts    map[string]store.Host
	found    map[*message]found
	pending  []logdb.Record
	lines    int
	slow     time.Duration // what the running interval's delays are multiplied by
}

// enroll adds the cast's hosts at the start of the simulated time.
func (f *filler) enroll(ctx context.Context) error {
	for _, h := range cast {
		// Nobody has the token this is the hash of.
		if err := f.o.Store.AddHost(ctx, h.name, enroll.Hash("simulated "+h.name), f.start); err != nil {
			return err
		}
		if err := f.o.Store.SetHostIntermittent(ctx, h.name, h.intermittent); err != nil {
			return err
		}
	}
	enrolled, err := f.o.Store.Hosts(ctx)
	if err != nil {
		return err
	}
	f.hosts = map[string]store.Host{}
	for _, h := range enrolled {
		if err := f.o.Store.SetJournalSince(ctx, h.ID, f.start); err != nil {
			return err
		}
		h.JournalSince = &f.start
		f.hosts[h.Name] = h
	}
	return nil
}

// hello makes each host report at the end of the simulated time, or all would be silent.
func (f *filler) hello(ctx context.Context) error {
	for _, h := range cast {
		hello := store.Hello{AgentVersion: version, ReportedName: h.name, Containers: []store.Container{}}
		for _, s := range h.sources {
			if !s.journal {
				hello.Containers = append(hello.Containers, store.Container{Runtime: s.runtime(), Name: s.name,
					Image: s.image, ID: sourceID(h, s)})
			}
		}
		if err := f.o.Store.PutHello(ctx, f.hosts[h.name].ID, hello, f.o.Now); err != nil {
			return err
		}
	}
	return nil
}

// sent is one line on its way and what it is one of.
type sent struct {
	line agentwire.Line
	of   *message
}

// interval simulates the measuring interval that begins at `at` minute by minute: each host's lines, the owner's
// decisions, the sample.
func (f *filler) interval(ctx context.Context, at time.Time) error {
	sample := store.StatSample{Time: at, DelayCounts: make([]int64, meter.Buckets)}
	// Most lines wait for their batch only, some for a hub that is being updated.
	f.slow = 1
	if f.rnd.Float64() < 0.03 {
		f.slow = time.Duration(4 + f.rnd.IntN(12))
	}
	for minute := at; minute.Before(at.Add(meter.Interval)); minute = minute.Add(step) {
		from, to := later(minute, f.start), minute.Add(step)
		if to.After(f.o.Now) {
			to = f.o.Now
		}
		if !from.Before(to) {
			continue
		}
		f.clock = to
		for i := range cast {
			if err := f.batch(ctx, &cast[i], from, to, &sample); err != nil {
				return err
			}
		}
		if err := f.decide(ctx, from, to); err != nil {
			return err
		}
	}
	size := int64(f.lines) * lineBytes
	sample.StoreBytes = &size
	return f.o.Store.AddStatSample(ctx, sample)
}

// batch sends what a host logged in [from, to) the way its agent and the hub do.
func (f *filler) batch(ctx context.Context, h *host, from, to time.Time, sample *store.StatSample) error {
	b := agentwire.Batch{Schema: agentwire.LogsSchema}
	var of []*message // per line
	for i := range h.sources {
		s := &h.sources[i]
		lines, err := f.linesOf(ctx, s, from, to)
		if err != nil {
			return err
		}
		if len(lines) == 0 {
			continue
		}
		c := agentwire.ContainerLines{ID: sourceID(*h, *s), Name: s.name, Image: s.image, Runtime: s.runtime()}
		for _, l := range lines {
			c.Lines = append(c.Lines, l.line)
			of = append(of, l.of)
		}
		b.Containers = append(b.Containers, c)
	}
	// A hello a minute, and a batch per 5 seconds in which anything was logged.
	batches := min(int64(len(of)), int64(to.Sub(from)/agentwire.BatchAge))
	sample.Requests += int64(to.Sub(from)/agentwire.Interval) + batches
	sample.BatchesOK += batches
	if len(of) == 0 {
		return nil
	}
	if err := ingest.Check(b); err != nil {
		return err
	}
	res := ingest.Convert(h.name, b, nil)
	if res.Stored != len(of) {
		return fmt.Errorf("%s: %d of %d lines taken", h.name, res.Stored, len(of))
	}
	// Silent: the demo's hub has no notifications.
	host, journal := alert.Arrivals(f.hosts[h.name], true, f.clock)
	for i := range res.Patterns {
		res.Patterns[i].Arrival = host
		if res.Journal[i] {
			res.Patterns[i].Arrival = journal
		}
	}
	ids, err := f.patterns.Assign(ctx, res.Patterns)
	if err != nil {
		return err
	}
	f.tally(res, sample)
	for i, id := range ids {
		res.Records[i].Fields[logdb.PatternField] = id
		f.found[of[i]] = found{id, res.Patterns[i].Template}
	}
	f.lines += len(of)
	f.pending = append(f.pending, res.Records...)
	if len(f.pending) < insertLines {
		return nil
	}
	return f.insert(ctx)
}

// tally adds a batch to the interval's sample.
func (f *filler) tally(res ingest.Result, sample *store.StatSample) {
	var t meter.Tally
	for _, p := range res.Patterns {
		t.Observe(f.slow * time.Duration(200+f.rnd.IntN(5400)) * time.Millisecond)
		if p.Raw {
			sample.Raw++
		} else {
			sample.ECS++
		}
		if f.rnd.IntN(400) == 0 {
			sample.Masked++
		}
	}
	for i, n := range t.Delay {
		sample.DelayCounts[i] += n
	}
	sample.Lines += int64(res.Stored)
	if f.slow > 1 {
		sample.Duplicates += int64(f.rnd.IntN(5)) // sent again after a timeout
	}
}

func (f *filler) insert(ctx context.Context) error {
	recs := f.pending
	f.pending = nil
	return f.o.Insert(ctx, ingest.StreamFields, recs)
}

// linesOf is what a source logged in [from, to), in order and no two at the same time.
func (f *filler) linesOf(ctx context.Context, s *source, from, to time.Time) ([]sent, error) {
	var out []sent
	for i := range s.messages {
		m := &s.messages[i]
		begins, ends := f.at(m.begins), f.o.Now
		if m.recent > 0 {
			begins = f.o.Now.Add(-time.Duration(m.recent) * time.Minute)
		}
		if m.ends > 0 {
			ends = f.at(m.ends)
		}
		first, last := later(from, begins), to
		if last.After(ends) {
			last = ends
		}
		if !first.Before(last) {
			continue
		}
		expected := m.perDay * f.o.Volume * activity(first) * last.Sub(first).Hours() / 24
		n := int(expected)
		if f.rnd.Float64() < expected-float64(n) {
			n++
		}
		if n == 0 && !begins.Before(from) {
			n = 1 // however rare it is, it began
		}
		for range n {
			ts := first.Add(time.Duration(f.rnd.Int64N(int64(last.Sub(first)))))
			line, err := f.render(ctx, s, m, ts)
			if err != nil {
				return nil, err
			}
			out = append(out, sent{line, m})
		}
	}
	slices.SortStableFunc(out, func(a, b sent) int { return a.line.TS.Compare(b.line.TS) })
	for i := 1; i < len(out); i++ {
		if out[i].line.TS.Equal(out[i-1].line.TS) {
			out[i].line.N = out[i-1].line.N + 1
		}
	}
	return out, nil
}

// at is the time a part of the simulated span has passed.
func (f *filler) at(part float64) time.Time {
	return f.start.Add(time.Duration(part * float64(f.o.Span)))
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// activity is how busy the apps are at a time, about 1 on average: quiet nights, quieter weekends.
func activity(t time.Time) float64 {
	hour := float64(t.Hour()) + float64(t.Minute())/60
	a := 1 - 0.7*math.Cos((hour-3)/24*2*math.Pi)
	if day := t.Weekday(); day == time.Saturday || day == time.Sunday {
		a *= 0.6
	}
	return a * (0.8 + 0.1*float64(t.YearDay()*7%5)) // no two days in a row are alike
}

// render is a message as its source writes it at ts.
func (f *filler) render(ctx context.Context, s *source, m *message, ts time.Time) (agentwire.Line, error) {
	line := agentwire.Line{TS: ts, Stream: agentwire.StreamStdout, Text: f.expand(m.text, ts)}
	switch {
	case s.journal:
		line.Stream, line.Level = agentwire.StreamJournal, strings.ToLower(m.level.String())
	case s.service != "":
		var buf bytes.Buffer
		_, tag, _ := strings.Cut(s.image, ":")
		rec := slog.NewRecord(ts, m.level, line.Text, 0)
		for _, label := range m.labels {
			key, value, _ := strings.Cut(f.expand(label, ts), "=")
			rec.AddAttrs(slog.String(key, value))
		}
		if err := logging.NewECSHandler(&buf, slog.LevelDebug, s.service, tag, nil).Handle(ctx, rec); err != nil {
			return line, err
		}
		line.Text = strings.TrimSuffix(buf.String(), "\n")
	}
	return line, nil
}

// expand replaces the variables of a text: {n} a number, {few} a small one, {ms} a duration, {pct}, {id}, {hex}, {ip}
// and the time as the programs write it, {clf} {err} {pg} {redis} {rfc}.
func (f *filler) expand(text string, ts time.Time) string {
	var b strings.Builder
	for {
		before, rest, ok := strings.Cut(text, "{")
		name, after, closed := strings.Cut(rest, "}")
		b.WriteString(before)
		if !ok || !closed {
			return b.String()
		}
		b.WriteString(f.variable(name, ts))
		text = after
	}
}

func (f *filler) variable(name string, ts time.Time) string {
	ts = ts.UTC()
	switch name {
	case "n":
		return strconv.Itoa(100 + f.rnd.IntN(90000))
	case "few":
		return strconv.Itoa(2 + f.rnd.IntN(28))
	case "ms":
		return strconv.Itoa(int(4 * math.Exp(5*f.rnd.Float64()))) // most are short
	case "pct":
		return strconv.Itoa(85+f.rnd.IntN(12)) + "%"
	case "id":
		return fmt.Sprintf("%08x-%04x-4%03x-8%03x-%012x", f.rnd.Uint32(), f.rnd.IntN(1<<16), f.rnd.IntN(1<<12),
			f.rnd.IntN(1<<12), f.rnd.Int64N(1<<48))
	case "hex":
		return fmt.Sprintf("%016x%016x%016x%016x", f.rnd.Uint64(), f.rnd.Uint64(), f.rnd.Uint64(), f.rnd.Uint64())
	case "ip":
		return []string{"192.0.2.", "198.51.100.", "203.0.113."}[f.rnd.IntN(3)] + strconv.Itoa(1+f.rnd.IntN(254))
	case "clf":
		return ts.Format("02/Jan/2006:15:04:05 -0700")
	case "err":
		return ts.Format("2006/01/02 15:04:05")
	case "pg":
		return ts.Format("2006-01-02 15:04:05.000")
	case "redis":
		return ts.Format("02 Jan 2006 15:04:05.000")
	case "rfc":
		return ts.Format(time.RFC3339Nano)
	}
	return "{" + name + "}"
}

// decide takes the owner's decisions of [from, to).
func (f *filler) decide(ctx context.Context, from, to time.Time) error {
	for i := range cast {
		for j := range cast[i].sources {
			for k := range cast[i].sources[j].messages {
				m := &cast[i].sources[j].messages[k]
				if at := f.at(m.decided); m.state == "" || at.Before(from) || !at.Before(to) {
					continue
				}
				if err := f.decideOn(ctx, m); err != nil {
					return fmt.Errorf("%q: %w", m.text, err)
				}
			}
		}
	}
	return nil
}

func (f *filler) decideOn(ctx context.Context, m *message) error {
	p, ok := f.found[m]
	if !ok {
		return errors.New("decided before it was logged")
	}
	id := p.id
	if m.varies != "" {
		group, err := f.patterns.Group(ctx, id, []int{slices.Index(strings.Split(p.template, " "), m.varies)}, false)
		if err != nil {
			return err
		}
		id = group.ID
	}
	return f.patterns.SetState(ctx, id, m.state)
}

// sourceID is the id the runtime would give a container.
func sourceID(h host, s source) string {
	if s.journal {
		return agentwire.JournalIDPrefix + s.name
	}
	sum := sha256.Sum256([]byte(h.name + "/" + s.name))
	return hex.EncodeToString(sum[:])
}
