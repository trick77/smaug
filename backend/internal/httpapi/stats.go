package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"

	"github.com/trick77/ship/kit/httpx"
	"github.com/trick77/ship/kit/version"

	"github.com/trick77/smaug/internal/logdb"
	"github.com/trick77/smaug/internal/meter"
	"github.com/trick77/smaug/internal/store"
)

const (
	// storeInfoTimeout bounds one reading of the log store's own facts.
	storeInfoTimeout = 10 * time.Second
	// recentIntervals is how many of the meter's intervals the rate is given for, the running one included.
	recentIntervals = 36
	// newPatternHours is how many hours new patterns are counted for, storageDays how many days the store's size is.
	newPatternHours = 720
	storageDays     = 30
	// pipelineRange is what the pipeline's sums cover.
	pipelineRange = day
)

// StoreInfoCache keeps what the log store last said about itself, so that no page view waits for it. Safe for
// concurrent use.
type StoreInfoCache struct {
	read func(context.Context) (logdb.StoreInfo, error)
	now  func() time.Time

	mu   sync.Mutex
	info logdb.StoreInfo
	at   time.Time // zero = never read
}

// NewStoreInfoCache returns an empty cache over read.
func NewStoreInfoCache(read func(context.Context) (logdb.StoreInfo, error), now func() time.Time) *StoreInfoCache {
	return &StoreInfoCache{read: read, now: now}
}

// Refresh reads the store's facts and returns its size. When it cannot, ok is false and the last ones stay.
func (c *StoreInfoCache) Refresh(ctx context.Context) (bytes int64, ok bool) {
	ctx, cancel := context.WithTimeout(ctx, storeInfoTimeout)
	defer cancel()
	info, err := c.read(ctx)
	if err != nil {
		return 0, false // not logged: /readyz tells when the store is down
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.info, c.at = info, c.now()
	return info.Bytes, true
}

// Get is what was read last and when, ok = false when nothing was yet.
func (c *StoreInfoCache) Get() (info logdb.StoreInfo, at time.Time, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.info, c.at, !c.at.IsZero()
}

// statsWindow is a range of the statistics page, the step it is counted in, and how many steps before it a moving
// average needs.
type statsWindow struct {
	span, step time.Duration
	lead       int
	hours      int // of the hourly counts
}

var statsWindows = map[string]statsWindow{
	"24h": {span: day, step: 30 * time.Minute, lead: 4, hours: 168},
	"7d":  {span: 7 * day, step: 2 * time.Hour, lead: 12, hours: 168},
	"30d": {span: 30 * day, step: 12 * time.Hour, lead: 14, hours: 672},
}

// bounds is the window that ends with the step now lies in. Truncate counts from the year 1, whole days before the
// epoch: the steps are aligned to both.
func (sw statsWindow) bounds(now time.Time) (start, end time.Time) {
	end = endOf(now, sw.step)
	return end.Add(-sw.span), end
}

// endOf is the end of the step now lies in.
func endOf(now time.Time, step time.Duration) time.Time { return now.UTC().Truncate(step).Add(step) }

func windowParam(r *http.Request) (statsWindow, error) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return statsWindow{}, errors.New("malformed query string")
	}
	sw, ok := statsWindows[q.Get("range")]
	if !ok {
		return statsWindow{}, errors.New("range must be 24h, 7d or 30d")
	}
	return sw, nil
}

// volumeStats is GET /api/v1/stats/volume's answer.
type volumeStats struct {
	countedRange
	LeadSteps int           `json:"leadSteps"`
	Buckets   []levelBucket `json:"buckets"` // LeadSteps before the range, then the range's
	Hourly    hourlyLines   `json:"hourly"`
	Apps      []appTotal    `json:"apps"` // most lines first, the hosts too
	Hosts     []hostTotal   `json:"hosts"`
}

type hourlyLines struct {
	Start   string        `json:"start"`
	Buckets []levelBucket `json:"buckets"`
}

type levelTotals struct {
	Error int `json:"error"`
	Warn  int `json:"warn"`
	Info  int `json:"info"`
	Debug int `json:"debug"`
	None  int `json:"none"`
}

type appTotal struct {
	App string `json:"app"`
	levelTotals
}

type hostTotal struct {
	Host string `json:"host"`
	levelTotals
}

func (a *api) getVolumeStats(w http.ResponseWriter, r *http.Request) {
	if a.d.LogHistogram == nil || a.d.LogAppTotals == nil || a.d.LogHostTotals == nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, "no log store")
		return
	}
	sw, err := windowParam(r)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	now := a.d.Now()
	start, end := sw.bounds(now)
	hourEnd := endOf(now, time.Hour)
	hourStart := hourEnd.Add(-time.Duration(sw.hours) * time.Hour)

	// The first read that fails ends the others.
	ctx, cancel := context.WithCancelCause(r.Context())
	defer cancel(nil)
	var wg sync.WaitGroup
	read := func(query func(ctx context.Context) error) {
		wg.Go(func() {
			ctx, done := context.WithTimeout(ctx, a.d.LogQueryTimeout)
			defer done()
			if err := query(ctx); err != nil {
				cancel(err)
			}
		})
	}
	var buckets, hourly []logdb.Bucket
	var apps, hosts []logdb.Total
	read(func(ctx context.Context) (err error) {
		buckets, err = a.d.LogHistogram(ctx, logdb.Filter{Start: start.Add(-time.Duration(sw.lead) * sw.step), End: end}, sw.step)
		return err
	})
	read(func(ctx context.Context) (err error) {
		hourly, err = a.d.LogHistogram(ctx, logdb.Filter{Start: hourStart, End: hourEnd}, time.Hour)
		return err
	})
	read(func(ctx context.Context) (err error) {
		apps, err = a.d.LogAppTotals(ctx, start, end)
		return err
	})
	read(func(ctx context.Context) (err error) {
		hosts, err = a.d.LogHostTotals(ctx, start, end)
		return err
	})
	wg.Wait()
	if err := context.Cause(ctx); err != nil {
		a.logStoreDown(w, r, err)
		return
	}
	answer := volumeStats{countedRange: rangeOf(start, end, sw.step), LeadSteps: sw.lead, Buckets: levelBuckets(buckets),
		Hourly: hourlyLines{Start: logTime(hourStart), Buckets: levelBuckets(hourly)},
		Apps:   make([]appTotal, 0, len(apps)), Hosts: make([]hostTotal, 0, len(hosts))}
	for _, t := range apps {
		answer.Apps = append(answer.Apps, appTotal{t.Name, totalsOf(t.Counts)})
	}
	for _, t := range hosts {
		answer.Hosts = append(answer.Hosts, hostTotal{t.Name, totalsOf(t.Counts)})
	}
	httpx.WriteJSON(w, http.StatusOK, answer)
}

func totalsOf(c logdb.LevelCounts) levelTotals {
	return levelTotals{Error: c[logdb.LevelError], Warn: c[logdb.LevelWarn], Info: c[logdb.LevelInfo],
		Debug: c[logdb.LevelDebug], None: c[logdb.LevelNone]}
}

func levelBuckets(buckets []logdb.Bucket) []levelBucket {
	out := make([]levelBucket, 0, len(buckets))
	for _, b := range buckets {
		t := totalsOf(b.Counts)
		out = append(out, levelBucket{Time: logTime(b.Time), Error: t.Error, Warn: t.Warn, Info: t.Info, Debug: t.Debug,
			None: t.None})
	}
	return out
}

// systemStats is GET /api/v1/stats/system's answer.
type systemStats struct {
	Hub          hubStats      `json:"hub"`
	LogStore     *logStoreInfo `json:"logStore"` // nil when never read
	Agents       []agentRow    `json:"agents"`
	Hosts        hostCounts    `json:"hosts"`
	Patterns     patternStats  `json:"patterns"`
	SamplesSince *string       `json:"samplesSince"` // nil before anything was measured
	Rate         rateStats     `json:"rate"`
	Requests     requestStats  `json:"requests"`
	Delay        []delayStep   `json:"delay"` // one per step of the range
	DelayTotal   delayStats    `json:"delayTotal"`
	Storage      []storageDay  `json:"storage"` // a day without a reading is missing
	Pipeline     pipelineStats `json:"pipeline"`
}

type hubStats struct {
	Version   string `json:"version"`
	StartedAt string `json:"startedAt"`
	Migration int64  `json:"migration"`
}

type logStoreInfo struct {
	At               string `json:"at"`
	Version          string `json:"version"`
	Bytes            int64  `json:"bytes"`
	Lines            int64  `json:"lines"`
	RetentionSeconds int64  `json:"retentionSeconds"`
	MaxBytes         int64  `json:"maxBytes"`
}

type agentRow struct {
	Host     string  `json:"host"`
	Version  string  `json:"version"`
	LastSeen *string `json:"lastSeen"`
}

type hostCounts struct {
	Reporting  int `json:"reporting"`
	Total      int `json:"total"` // without those switched off as expected
	Containers int `json:"containers"`
}

type patternStats struct {
	Total     int       `json:"total"`
	WithLevel int       `json:"withLevel"`
	Muted     int       `json:"muted"`
	New24h    int       `json:"new24h"`
	NewHourly hourlyNew `json:"newHourly"`
}

type hourlyNew struct {
	Start  string `json:"start"`
	Counts []int  `json:"counts"`
}

type rateStats struct {
	LinesPerSecond float64   `json:"linesPerSecond"` // over the running interval and the one before
	Recent         []float64 `json:"recent"`         // per interval, the running one last
}

// requestStats is the agents' requests, over the same times as rateStats.
type requestStats struct {
	PerMinute float64   `json:"perMinute"`
	Recent    []float64 `json:"recent"`
}

// delayStats is how long lines took to the hub, nil without lines.
type delayStats struct {
	P50Ms *int64 `json:"p50Ms"`
	P95Ms *int64 `json:"p95Ms"`
	Over  bool   `json:"over"` // P95Ms is the highest delay measured, the real one is above
}

type delayStep struct {
	Time string `json:"time"`
	delayStats
}

type storageDay struct {
	Time  string `json:"time"`
	Bytes int64  `json:"bytes"`
}

type pipelineStats struct {
	BatchesAccepted int64 `json:"batchesAccepted"`
	BatchesRefused  int64 `json:"batchesRefused"`
	Lines           int64 `json:"lines"`
	Duplicates      int64 `json:"duplicates"`
	Masked          int64 `json:"masked"`
	ECS             int64 `json:"ecs"`
	Raw             int64 `json:"raw"`
	NotifySent      int64 `json:"notifySent"`
	NotifyFailed    int64 `json:"notifyFailed"`
}

// getSystemStats never asks the log store: it answers when that is down.
func (a *api) getSystemStats(w http.ResponseWriter, r *http.Request) {
	sw, err := windowParam(r)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	now := a.d.Now().UTC()
	answer := systemStats{Hub: hubStats{Version: version.String(), StartedAt: logTime(a.d.Started),
		Migration: store.SchemaVersion()}, LogStore: a.logStoreInfo()}
	if answer.Agents, answer.Hosts, err = a.agentStats(r.Context(), now); err != nil {
		failed(w, r, err)
		return
	}
	if answer.Patterns, err = a.patternStats(r.Context(), now); err != nil {
		failed(w, r, err)
		return
	}
	start, end := sw.bounds(now)
	storageStart := now.Truncate(day).Add(-(storageDays - 1) * day)
	from := start
	if storageStart.Before(from) {
		from = storageStart
	}
	samples, since, err := a.samples(r.Context(), from, end)
	if err != nil {
		failed(w, r, err)
		return
	}
	if !since.IsZero() {
		s := logTime(since)
		answer.SamplesSince = &s
	}
	answer.Rate.LinesPerSecond, answer.Rate.Recent = rateOf(samples, now, time.Second,
		func(s store.StatSample) int64 { return s.Lines })
	answer.Requests.PerMinute, answer.Requests.Recent = rateOf(samples, now, time.Minute,
		func(s store.StatSample) int64 { return s.Requests })
	answer.Delay, answer.DelayTotal = delaysOf(samples, start, end, sw.step)
	answer.Storage = storageOf(samples, storageStart)
	answer.Pipeline = pipelineOf(samples, now.Add(-pipelineRange))
	httpx.WriteJSON(w, http.StatusOK, answer)
}

func (a *api) logStoreInfo() *logStoreInfo {
	if a.d.StoreInfo == nil {
		return nil
	}
	info, at, ok := a.d.StoreInfo.Get()
	if !ok {
		return nil
	}
	return &logStoreInfo{At: logTime(at), Version: info.Version, Bytes: info.Bytes, Lines: info.Lines,
		RetentionSeconds: int64(info.Retention / time.Second), MaxBytes: info.MaxBytes}
}

func (a *api) agentStats(ctx context.Context, now time.Time) ([]agentRow, hostCounts, error) {
	hosts, err := a.d.Store.Hosts(ctx)
	rows, counts := make([]agentRow, 0, len(hosts)), hostCounts{}
	for _, h := range hosts {
		row := agentRow{Host: h.Name, Version: h.AgentVersion}
		if h.LastSeen != nil {
			at := logTime(*h.LastSeen)
			row.LastSeen = &at
		}
		rows = append(rows, row)
		st := state(h, now)
		if st == stateOK {
			counts.Reporting++
		}
		// One that never reported counts, marked or not: that is a wrong setup, not a host that is off.
		if !h.Intermittent || st != stateStale {
			counts.Total++
		}
		counts.Containers += len(h.Containers)
	}
	return rows, counts, err
}

func (a *api) patternStats(ctx context.Context, now time.Time) (patternStats, error) {
	totals, err := a.d.Store.PatternTotals(ctx, now)
	if err != nil {
		return patternStats{}, err
	}
	start := endOf(now, time.Hour).Add(-newPatternHours * time.Hour)
	counts, err := a.d.Store.NewPatternsHourly(ctx, start, newPatternHours)
	return patternStats{Total: totals.Total, WithLevel: totals.WithLevel, Muted: totals.Muted, New24h: totals.New24h,
		NewHourly: hourlyNew{Start: logTime(start), Counts: counts}}, err
}

// samples is the measurements of [from, to), the oldest first, with those not saved yet; since is when the first ever
// was made, zero without one.
func (a *api) samples(ctx context.Context, from, to time.Time) (samples []store.StatSample, since time.Time, err error) {
	read := func() (err error) {
		if samples, err = a.d.Store.StatSamples(ctx, from, to); err != nil {
			return err
		}
		since, _, err = a.d.Store.OldestStatSample(ctx)
		return err
	}
	if a.d.Meter == nil {
		err = read()
		return samples, since, err
	}
	// The meter saves nothing while read runs: no interval is missing for a moment or counted twice.
	unsaved, err := a.d.Meter.Unsaved(read)
	if err != nil {
		return nil, since, err
	}
	for _, s := range unsaved {
		if since.IsZero() || s.Time.Before(since) {
			since = s.Time
		}
		if s.Time.Before(from) || !s.Time.Before(to) {
			continue
		}
		i, saved := slices.BinarySearchFunc(samples, s.Time, func(a store.StatSample, at time.Time) int { return a.Time.Compare(at) })
		if saved { // after a restart the database has the interval's first part
			samples[i] = sumOf(samples[i], s)
		} else {
			samples = slices.Insert(samples, i, s)
		}
	}
	return samples, since, nil
}

// sumOf adds the counters of two samples. The store's size is b's, the later one, if it was read; the time is a's.
func sumOf(a, b store.StatSample) store.StatSample {
	if b.StoreBytes != nil {
		a.StoreBytes = b.StoreBytes
	}
	a.BatchesOK += b.BatchesOK
	a.BatchesRefused += b.BatchesRefused
	a.Lines += b.Lines
	a.Duplicates += b.Duplicates
	a.ECS += b.ECS
	a.Raw += b.Raw
	a.Masked += b.Masked
	a.NotifySent += b.NotifySent
	a.NotifyFailed += b.NotifyFailed
	a.Requests += b.Requests
	delays := make([]int64, meter.Buckets)
	addDelays(delays, a.DelayCounts)
	addDelays(delays, b.DelayCounts)
	a.DelayCounts = delays
	return a
}

// addDelays adds counts, which may be shorter, to sum.
func addDelays(sum, counts []int64) {
	for i, n := range counts[:min(len(counts), len(sum))] {
		sum[i] += n
	}
}

// rateOf is what count reads from the samples, per unit: the mean over the running interval and the one before, and one
// value per recent interval, the running one last.
func rateOf(samples []store.StatSample, now time.Time, unit time.Duration, count func(store.StatSample) int64) (
	mean float64, recent []float64) {
	running := now.Truncate(meter.Interval)
	first := running.Add(-(recentIntervals - 1) * meter.Interval)
	var counts [recentIntervals]int64
	for _, s := range samples {
		if i := int(s.Time.Sub(first) / meter.Interval); !s.Time.Before(first) && i < recentIntervals {
			counts[i] += count(s)
		}
	}
	per := func(n int64, d time.Duration) float64 { return float64(n) / (d.Seconds() / unit.Seconds()) }
	const last = recentIntervals - 1
	elapsed := max(now.Sub(running), time.Second) // not 0 as it begins
	recent = make([]float64, recentIntervals)
	for i, n := range counts {
		recent[i] = per(n, meter.Interval)
	}
	// Over one unit at least, what is missing of it at the rate before: a single hello in the interval's first second is
	// not 60 a minute, nor is a steady rate a drop.
	recent[last] = per(counts[last], max(elapsed, unit))
	if elapsed < unit {
		recent[last] += recent[last-1] * float64(unit-elapsed) / float64(unit)
	}
	return per(counts[last-1]+counts[last], meter.Interval+elapsed), recent
}

// delaysOf reads the delays per step of [start, end) and over all of it.
func delaysOf(samples []store.StatSample, start, end time.Time, step time.Duration) ([]delayStep, delayStats) {
	perStep := make([][meter.Buckets]int64, end.Sub(start)/step)
	var total [meter.Buckets]int64
	for _, s := range samples {
		if s.Time.Before(start) || !s.Time.Before(end) {
			continue
		}
		addDelays(perStep[s.Time.Sub(start)/step][:], s.DelayCounts)
		addDelays(total[:], s.DelayCounts)
	}
	out := make([]delayStep, len(perStep))
	for i := range perStep {
		out[i] = delayStep{logTime(start.Add(time.Duration(i) * step)), delayOf(perStep[i][:])}
	}
	return out, delayOf(total[:])
}

func delayOf(counts []int64) delayStats {
	p50, _, ok := meter.Quantile(counts, 0.5)
	if !ok {
		return delayStats{}
	}
	p95, over, _ := meter.Quantile(counts, 0.95)
	p50Ms, p95Ms := p50.Milliseconds(), p95.Milliseconds()
	return delayStats{P50Ms: &p50Ms, P95Ms: &p95Ms, Over: over}
}

// storageOf is the last size read on each day (UTC) from start on; samples are ordered.
func storageOf(samples []store.StatSample, start time.Time) []storageDay {
	out := []storageDay{}
	var last time.Time
	for _, s := range samples {
		if s.StoreBytes == nil || s.Time.Before(start) {
			continue
		}
		d := storageDay{Time: logTime(s.Time), Bytes: *s.StoreBytes}
		if at := s.Time.UTC().Truncate(day); len(out) > 0 && at.Equal(last) {
			out[len(out)-1] = d
		} else {
			out, last = append(out, d), at
		}
	}
	return out
}

// pipelineOf sums the intervals that began after since.
func pipelineOf(samples []store.StatSample, since time.Time) pipelineStats {
	var sum store.StatSample
	for _, s := range samples {
		if s.Time.After(since) {
			sum = sumOf(sum, s)
		}
	}
	return pipelineStats{BatchesAccepted: sum.BatchesOK, BatchesRefused: sum.BatchesRefused, Lines: sum.Lines,
		Duplicates: sum.Duplicates, Masked: sum.Masked, ECS: sum.ECS, Raw: sum.Raw, NotifySent: sum.NotifySent,
		NotifyFailed: sum.NotifyFailed}
}
