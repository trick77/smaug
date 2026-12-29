package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trick77/ship/kit/version"

	"github.com/trick77/smaug/internal/logdb"
	"github.com/trick77/smaug/internal/meter"
	"github.com/trick77/smaug/internal/store"
)

const (
	volumePath = "/api/v1/stats/volume"
	systemPath = "/api/v1/stats/system"
)

// fakeVolume is a log store that counts; its reads run concurrently. What it answers is set before.
type fakeVolume struct {
	t           *testing.T
	apps, hosts []logdb.Total

	mu    sync.Mutex
	reads map[string][2]time.Time // range by query, a histogram's step in its name
	errs  map[string]error
}

func (s *fakeVolume) read(ctx context.Context, query string, start, end time.Time) error {
	if _, ok := ctx.Deadline(); !ok {
		s.t.Errorf("%s without a deadline", query)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads[query] = [2]time.Time{start, end}
	return s.errs[query]
}

func (s *fakeVolume) deps(d *Deps) {
	// A bucket per step, each with its number of lines.
	d.LogHistogram = func(ctx context.Context, f logdb.Filter, step time.Duration) (out []logdb.Bucket, err error) {
		for at := f.Start; at.Before(f.End); at = at.Add(step) {
			out = append(out, logdb.Bucket{Time: at, Counts: logdb.LevelCounts{logdb.LevelError: len(out)}})
		}
		return out, s.read(ctx, step.String(), f.Start, f.End)
	}
	d.LogAppTotals = func(ctx context.Context, start, end time.Time) ([]logdb.Total, error) {
		return s.apps, s.read(ctx, "apps", start, end)
	}
	d.LogHostTotals = func(ctx context.Context, start, end time.Time) ([]logdb.Total, error) {
		return s.hosts, s.read(ctx, "hosts", start, end)
	}
}

func volumeFixture(t *testing.T, change ...func(*Deps)) (*fixture, *fakeVolume) {
	t.Helper()
	s := &fakeVolume{t: t, reads: map[string][2]time.Time{}, errs: map[string]error{}}
	return newFixture(t, append([]func(*Deps){s.deps}, change...)...), s
}

func TestStatsPages_range(t *testing.T) {
	fx, s := volumeFixture(t)
	for _, path := range []string{volumePath, systemPath} {
		for query, want := range map[string]string{"": "range must be 24h, 7d or 30d", "?range=": "range must be 24h, 7d or 30d",
			"?range=1h": "range must be 24h, 7d or 30d", "?range=24h&x=%zz": "malformed query string"} {
			rec := fx.adminGet(path + query)
			if rec.Code != http.StatusBadRequest || rec.Body.String() != `{"error":"`+want+`"}`+"\n" {
				t.Errorf("%s%s = %d %s, want 400 %s", path, query, rec.Code, rec.Body, want)
			}
		}
	}
	if len(s.reads) != 0 {
		t.Errorf("the store was asked: %v", s.reads)
	}
}

// Made for the UI only.
func TestStatsPages_apiToken(t *testing.T) {
	fx, _ := volumeFixture(t, withNotify(answers(nil), pushover))
	c := fx.mint(t, "mac", 90)
	for path, method := range map[string]string{volumePath + "?range=24h": http.MethodGet, systemPath + "?range=24h": http.MethodGet,
		notificationsPath: http.MethodGet, notifyTestPath: http.MethodPost} {
		if code := fx.code(method, path, c.Secret); code != http.StatusForbidden {
			t.Errorf("%s with an API token = %d, want 403", path, code)
		}
		if code := fx.do(method, path, "").Code; code != http.StatusUnauthorized {
			t.Errorf("%s signed out = %d, want 401", path, code)
		}
		if code := fx.do(method, path, "", "Authorization", "Bearer "+adminToken).Code; code != http.StatusOK {
			t.Errorf("%s with the admin token = %d, want 200", path, code)
		}
	}
}

func TestVolumeStats_ranges(t *testing.T) {
	at := func(day, h, m int) time.Time { return time.Date(2026, 12, day, h, m, 0, 0, time.UTC) }
	for _, tc := range []struct {
		name         string
		now          time.Time
		start, end   time.Time
		step         time.Duration
		lead, counts int
		hours        int
		hourEnd      time.Time
	}{
		{"24h", at(24, 10, 0), at(23, 10, 30), at(24, 10, 30), 30 * time.Minute, 4, 52, 168, at(24, 11, 0)},
		{"24h", at(24, 9, 59), at(23, 10, 0), at(24, 10, 0), 30 * time.Minute, 4, 52, 168, at(24, 10, 0)},
		{"7d", at(24, 11, 20), at(17, 12, 0), at(24, 12, 0), 2 * time.Hour, 12, 96, 168, at(24, 12, 0)},
		{"30d", at(24, 11, 20), at(-6, 12, 0), at(24, 12, 0), 12 * time.Hour, 14, 74, 672, at(24, 12, 0)},
	} {
		fx, s := volumeFixture(t)
		fx.now = tc.now.In(time.FixedZone("CET", 3600))
		var got volumeStats
		fx.admin(t, volumePath+"?range="+tc.name, &got)
		if got.countedRange != rangeOf(tc.start, tc.end, tc.step) || got.LeadSteps != tc.lead {
			t.Errorf("%s at %s: %+v, %d lead steps", tc.name, tc.now, got.countedRange, got.LeadSteps)
		}
		leadStart := tc.start.Add(-time.Duration(tc.lead) * tc.step)
		if len(got.Buckets) != tc.counts || got.Buckets[0].Time != logTime(leadStart) || got.Buckets[1].Error != 1 {
			t.Errorf("%s: %d buckets from %+v", tc.name, len(got.Buckets), got.Buckets[0])
		}
		hourStart := tc.hourEnd.Add(-time.Duration(tc.hours) * time.Hour)
		if h := got.Hourly; h.Start != logTime(hourStart) || len(h.Buckets) != tc.hours || h.Buckets[0].Time != h.Start {
			t.Errorf("%s: %d hours from %s", tc.name, len(h.Buckets), h.Start)
		}
		if want := map[string][2]time.Time{tc.step.String(): {leadStart, tc.end}, "1h0m0s": {hourStart, tc.hourEnd},
			"apps": {tc.start, tc.end}, "hosts": {tc.start, tc.end}}; !reflect.DeepEqual(s.reads, want) {
			t.Errorf("%s: reads %v, want %v", tc.name, s.reads, want)
		}
	}
}

func TestVolumeStats_totals(t *testing.T) {
	fx, s := volumeFixture(t)
	if body := fx.adminGet(volumePath + "?range=24h").Body.String(); !strings.HasSuffix(body, `"apps":[],"hosts":[]}`+"\n") {
		t.Errorf("no lines: %s", body)
	}
	s.apps = []logdb.Total{{Name: "flow", Counts: logdb.LevelCounts{1, 2, 3, 4, 5}}, {Name: "a", Counts: logdb.LevelCounts{1}}}
	s.hosts = []logdb.Total{{Name: "web1", Counts: logdb.LevelCounts{2, 2, 3, 4, 5}}}
	want := `"apps":[{"app":"flow","error":5,"warn":4,"info":3,"debug":2,"none":1},` +
		`{"app":"a","error":0,"warn":0,"info":0,"debug":0,"none":1}],` +
		`"hosts":[{"host":"web1","error":5,"warn":4,"info":3,"debug":2,"none":2}]}` + "\n"
	if body := fx.adminGet(volumePath + "?range=24h").Body.String(); !strings.HasSuffix(body, want) {
		t.Errorf("answer = %s, want it to end in %s", body, want)
	}
}

func TestVolumeStats_unavailable(t *testing.T) {
	for name, drop := range map[string]func(*Deps){
		"histogram": func(d *Deps) { d.LogHistogram = nil },
		"apps":      func(d *Deps) { d.LogAppTotals = nil },
		"hosts":     func(d *Deps) { d.LogHostTotals = nil },
	} {
		fx, _ := volumeFixture(t, drop)
		rec := fx.adminGet(volumePath + "?range=24h")
		if rec.Code != http.StatusServiceUnavailable || rec.Body.String() != `{"error":"no log store"}`+"\n" {
			t.Errorf("without %s = %d %s, want 503", name, rec.Code, rec.Body)
		}
		if code := fx.adminGet(systemPath + "?range=24h").Code; code != http.StatusOK {
			t.Errorf("system without %s = %d, want 200", name, code)
		}
	}
	for _, query := range []string{"30m0s", "1h0m0s", "apps", "hosts"} {
		fx, s := volumeFixture(t)
		s.errs[query] = errors.New("status 400: s3cret")
		rec := fx.adminGet(volumePath + "?range=24h")
		if rec.Code != http.StatusServiceUnavailable || rec.Body.String() != `{"error":"log store unavailable"}`+"\n" {
			t.Errorf("%s fails: %d %s, want 503", query, rec.Code, rec.Body)
		}
	}
}

func TestStoreInfoCache(t *testing.T) {
	now := logStart
	info, down := logdb.StoreInfo{Version: "v1", Bytes: 7}, error(nil)
	c := NewStoreInfoCache(func(ctx context.Context) (logdb.StoreInfo, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("read without a deadline")
		}
		return info, down
	}, func() time.Time { return now })
	if _, _, ok := c.Get(); ok {
		t.Error("something is there before the first read")
	}
	if n, ok := c.Refresh(t.Context()); n != 7 || !ok {
		t.Errorf("Refresh = %d, %v", n, ok)
	}
	now, info, down = now.Add(time.Hour), logdb.StoreInfo{}, errors.New("down")
	if n, ok := c.Refresh(t.Context()); n != 0 || ok {
		t.Errorf("Refresh of a store that is down = %d, %v", n, ok)
	}
	if got, at, ok := c.Get(); got.Bytes != 7 || !at.Equal(logStart) || !ok {
		t.Errorf("Get = %+v, %v, %v, want what was read first", got, at, ok)
	}
}

// system asks for the page.
func (fx *fixture) system(t *testing.T, window string) (got systemStats) {
	t.Helper()
	fx.admin(t, systemPath+"?range="+window, &got)
	return got
}

// addSample stores one interval's measurements, delays by bucket.
func (fx *fixture) addSample(t *testing.T, s store.StatSample, delays map[int]int64) {
	t.Helper()
	s.DelayCounts = make([]int64, meter.Buckets)
	for i, n := range delays {
		s.DelayCounts[i] = n
	}
	if err := fx.store.AddStatSample(t.Context(), s); err != nil {
		t.Fatal(err)
	}
}

func TestSystemStats_empty(t *testing.T) {
	started := logStart.Add(time.Minute)
	fx := newFixture(t, func(d *Deps) { d.Started = started })
	got := fx.system(t, "24h")
	if got.Hub != (hubStats{version.String(), logTime(started), store.SchemaVersion()}) {
		t.Errorf("hub = %+v", got.Hub)
	}
	if got.LogStore != nil || got.SamplesSince != nil || got.DelayTotal != (delayStats{}) || got.Rate.LinesPerSecond != 0 ||
		got.Pipeline != (pipelineStats{}) {
		t.Errorf("without a measurement: %+v", got)
	}
	if got.Storage == nil || len(got.Storage) != 0 || len(got.Rate.Recent) != recentIntervals || len(got.Delay) != 48 {
		t.Errorf("storage %v, %d rates, %d delays", got.Storage, len(got.Rate.Recent), len(got.Delay))
	}
	if want := []agentRow{{Host: "web1"}}; !reflect.DeepEqual(got.Agents, want) || got.Hosts != (hostCounts{Total: 1}) {
		t.Errorf("agents = %+v, hosts = %+v", got.Agents, got.Hosts)
	}
	if err := fx.store.DeleteHost(t.Context(), "web1"); err != nil {
		t.Fatal(err)
	}
	if agents := fx.system(t, "24h").Agents; agents == nil {
		t.Error("agents = null without a host")
	}
}

func TestSystemStats_hosts(t *testing.T) {
	cache := NewStoreInfoCache(func(context.Context) (logdb.StoreInfo, error) {
		return logdb.StoreInfo{Version: "v1.56.0", Bytes: 5, Lines: 6, Retention: day, MaxBytes: 7}, nil
	}, func() time.Time { return logStart })
	cache.Refresh(t.Context())
	fx := newFixture(t, func(d *Deps) { d.StoreInfo = cache })
	fx.addHost(t, "db1", "agt_db1")
	fx.addHost(t, "old", "agt_old")
	hello := validHello()
	seen := fx.now
	if rec := fx.hello(t, hostToken, hello); rec.Code != http.StatusNoContent {
		t.Fatalf("hello = %d", rec.Code)
	}
	fx.now = fx.now.Add(-time.Hour)
	fx.hello(t, "agt_old", hello)
	fx.now = seen
	got := fx.system(t, "24h")
	if want := (logStoreInfo{logTime(logStart), "v1.56.0", 5, 6, 86400, 7}); got.LogStore == nil || *got.LogStore != want {
		t.Errorf("log store = %+v, want %+v", got.LogStore, want)
	}
	if want := (hostCounts{Reporting: 1, Total: 3, Containers: 2 * len(hello.Containers)}); got.Hosts != want {
		t.Errorf("hosts = %+v, want %+v", got.Hosts, want)
	}
	for _, a := range got.Agents {
		switch {
		case a.Host == "db1" && (a.LastSeen != nil || a.Version != ""),
			a.Host == "web1" && (a.LastSeen == nil || *a.LastSeen != logTime(seen) || a.Version != hello.AgentVersion):
			t.Errorf("agent %+v", a)
		}
	}
}

// Of the hosts that are not always on, only one that is off is left out of the total, its containers are not.
func TestSystemStats_intermittentHosts(t *testing.T) {
	fx := newFixture(t) // web1 never reports
	fx.addHost(t, "nas", "agt_nas")
	hello := validHello()
	if rec := fx.hello(t, "agt_nas", hello); rec.Code != http.StatusNoContent {
		t.Fatalf("hello = %d", rec.Code)
	}
	want := func(when string, reporting, total int) {
		t.Helper()
		want := hostCounts{Reporting: reporting, Total: total, Containers: len(hello.Containers)}
		if got := fx.system(t, "24h").Hosts; got != want {
			t.Errorf("%s: hosts = %+v, want %+v", when, got, want)
		}
	}
	mark := func(name string) {
		t.Helper()
		if err := fx.store.SetHostIntermittent(t.Context(), name, true); err != nil {
			t.Fatal(err)
		}
	}
	mark("web1")
	want("marked, never reported", 1, 2)
	mark("nas")
	want("marked, reporting", 1, 2)
	fx.now = fx.now.Add(time.Hour)
	want("marked, off", 0, 1)
}

func TestSystemStats_patterns(t *testing.T) {
	fx := newFixture(t) // it is 10:00
	fx.now = fx.now.Add(20 * time.Minute)
	fx.addPattern(t, store.Pattern{ID: "old", Level: "error"})
	fx.addPattern(t, store.Pattern{ID: "first hour", FirstSeen: fx.now.Add(-719 * time.Hour)})
	fx.addPattern(t, store.Pattern{ID: "now", Level: "warn", FirstSeen: fx.now, Silent: true}) // as without channels
	fx.mute(t, "old")
	got := fx.system(t, "24h").Patterns
	hourly := got.NewHourly
	got.NewHourly = hourlyNew{}
	if want := (patternStats{Total: 3, WithLevel: 2, Muted: 1, New24h: 1}); !reflect.DeepEqual(got, want) {
		t.Errorf("patterns = %+v, want %+v", got, want)
	}
	start := time.Date(2026, 11, 24, 11, 0, 0, 0, time.UTC)
	if n := len(hourly.Counts); n != 720 || hourly.Start != logTime(start) || hourly.Counts[0] != 1 || hourly.Counts[719] != 1 {
		t.Errorf("%d hours from %s: %v", n, hourly.Start, hourly.Counts)
	}
}

// A restart inside the interval: its first part is in the database, the second only counted yet.
func TestSystemStats_runningSample(t *testing.T) {
	var m *meter.Meter
	fx := newFixture(t, withMeter(&m)) // the running interval begins at 10:00
	running := fx.now
	fx.now = running.Add(5 * time.Minute)
	if got := fx.system(t, "24h"); got.SamplesSince != nil {
		t.Errorf("since %s, nothing was counted", *got.SamplesSince)
	}
	tally := meter.Tally{Lines: 100, Duplicates: 1, ECS: 60, Raw: 40, Masked: 2}
	for range 100 {
		tally.Observe(0)
	}
	m.Accepted(tally)
	m.Refused()
	m.Notified(3, 4)
	got := fx.system(t, "24h")
	want := pipelineStats{1, 1, 100, 1, 2, 60, 40, 3, 4}
	if got.Pipeline != want || got.SamplesSince == nil || *got.SamplesSince != logTime(running) {
		t.Errorf("counted only: %+v since %v, want %+v", got.Pipeline, got.SamplesSince, want)
	}

	size := int64(9)
	fx.addSample(t, store.StatSample{Time: running, BatchesOK: 1, Lines: 900, ECS: 900, StoreBytes: &size}, map[int]int64{3: 900})
	fx.addSample(t, store.StatSample{Time: running.Add(-meter.Interval), BatchesOK: 1, Lines: 1700}, nil)
	got = fx.system(t, "24h")
	want = pipelineStats{3, 1, 2700, 1, 2, 960, 40, 3, 4}
	if got.Pipeline != want || *got.SamplesSince != logTime(running.Add(-meter.Interval)) {
		t.Errorf("with the stored part: %+v since %s, want %+v", got.Pipeline, *got.SamplesSince, want)
	}
	// 2700 lines in the 10 minutes before and the 5 of now.
	if r := got.Rate; r.LinesPerSecond != 3 || r.Recent[35] != 1000.0/300 || r.Recent[34] != 1700.0/600 {
		t.Errorf("rate = %v, recent %v", r.LinesPerSecond, r.Recent[34:])
	}
	if p := got.DelayTotal; p.P50Ms == nil || *p.P50Ms != 800 {
		t.Errorf("delay = %+v, want a median of 800 ms", p)
	}
	if want := []storageDay{{logTime(running), 9}}; !slices.Equal(got.Storage, want) {
		t.Errorf("storage = %v, want %v", got.Storage, want)
	}
}

// Intervals that ended but are not saved yet count too, one of them on top of what a run before stored.
func TestSystemStats_unsavedSamples(t *testing.T) {
	var m *meter.Meter
	fx := newFixture(t, withMeter(&m)) // its Run is not called, so nothing gets saved
	first := fx.now
	fx.addSample(t, store.StatSample{Time: first, BatchesOK: 1, Lines: 10}, map[int]int64{0: 10})
	fx.addSample(t, store.StatSample{Time: first.Add(meter.Interval), BatchesOK: 1, Lines: 100}, nil)
	for i, lines := range []int64{1, 0, 1000, 10000} {
		fx.now = first.Add(time.Duration(i) * meter.Interval)
		if lines > 0 {
			m.Accepted(meter.Tally{Lines: lines})
		}
	}
	got := fx.system(t, "24h")
	if p := got.Pipeline; p.Lines != 11111 || p.BatchesAccepted != 5 {
		t.Errorf("pipeline = %+v, want 11111 lines in 5 batches", p)
	}
	if *got.SamplesSince != logTime(first) {
		t.Errorf("since %s, want %s", *got.SamplesSince, logTime(first))
	}
	want := []float64{11.0 / 600, 100.0 / 600, 1000.0 / 600, 10000}
	if r := got.Rate.Recent[recentIntervals-4:]; !slices.Equal(r, want) {
		t.Errorf("recent = %v, want %v", r, want)
	}
}

func TestSumOf_storeBytes(t *testing.T) {
	older, later := int64(1), int64(2)
	a, b := store.StatSample{StoreBytes: &older}, store.StatSample{StoreBytes: &later}
	if got := sumOf(a, b).StoreBytes; got != &later {
		t.Errorf("size = %v, want the later one", got)
	}
	if got := sumOf(a, store.StatSample{}).StoreBytes; got != &older {
		t.Errorf("size = %v, want the only one", got)
	}
}

func TestSystemStats_rate(t *testing.T) {
	fx := newFixture(t) // a new interval begins right now
	for i, n := range map[int]int64{1: 600, 35: 1200, 36: 60000} {
		fx.addSample(t, store.StatSample{Time: fx.now.Add(-time.Duration(i) * meter.Interval), BatchesOK: 1, Lines: n}, nil)
	}
	want := make([]float64, recentIntervals)
	want[34], want[0] = 1, 2
	got := fx.system(t, "24h").Rate
	if !slices.Equal(got.Recent, want) {
		t.Errorf("recent = %v, want %v", got.Recent, want)
	}
	if math.Abs(got.LinesPerSecond-600.0/601) > 1e-9 {
		t.Errorf("rate = %v", got.LinesPerSecond)
	}
}

func TestSystemStats_requests(t *testing.T) {
	var m *meter.Meter
	fx := newFixture(t, withMeter(&m))
	running := fx.now
	fx.addSample(t, store.StatSample{Time: running.Add(-meter.Interval), Requests: 600}, nil)
	fx.addSample(t, store.StatSample{Time: running, Requests: 28}, nil) // before a restart
	m.Requested()
	m.Requested()
	for _, tc := range []struct {
		elapsed      time.Duration
		mean, newest float64
	}{
		{30 * time.Second, 630 / 10.5, 60}, // half a minute of now, half at the rate before
		{5 * time.Minute, 630 / 15.0, 6},
	} {
		fx.now = running.Add(tc.elapsed)
		got := fx.system(t, "24h").Requests
		if len(got.Recent) != recentIntervals {
			t.Fatalf("%d intervals", len(got.Recent))
		}
		if r := got.Recent[recentIntervals-3:]; got.PerMinute != tc.mean || !slices.Equal(r, []float64{0, 60, tc.newest}) {
			t.Errorf("after %s: %v per minute, recent %v, want %v and %v last", tc.elapsed, got.PerMinute, r, tc.mean, tc.newest)
		}
	}
}

func TestSystemStats_delay(t *testing.T) {
	fx := newFixture(t) // 10:00, the 24h range is [10:30, 10:30)
	at := func(h, m int) time.Time { return time.Date(2026, 12, 23, h, m, 0, 0, time.UTC) }
	fx.addSample(t, store.StatSample{Time: at(10, 20), BatchesOK: 1}, map[int]int64{9: 1000}) // before the range
	fx.addSample(t, store.StatSample{Time: at(10, 30), BatchesOK: 1}, map[int]int64{0: 60})
	fx.addSample(t, store.StatSample{Time: at(10, 50), BatchesOK: 1}, map[int]int64{1: 40})
	fx.addSample(t, store.StatSample{Time: at(11, 0), BatchesOK: 1}, map[int]int64{0: 9, meter.Buckets - 1: 1})
	got := fx.system(t, "24h")
	ms := func(n int64) *int64 { return &n }
	want := []delayStep{{logTime(at(10, 30)), delayStats{ms(100), ms(200), false}},
		{logTime(at(11, 0)), delayStats{ms(100), ms(3276800), true}}, {logTime(at(11, 30)), delayStats{}}}
	if !reflect.DeepEqual(got.Delay[:3], want) || !reflect.DeepEqual(got.DelayTotal, want[0].delayStats) {
		t.Errorf("delay = %+v, total %+v", got.Delay[:3], got.DelayTotal)
	}
	for window, steps := range map[string]int{"24h": 48, "7d": 84, "30d": 60} {
		if n := len(fx.system(t, window).Delay); n != steps {
			t.Errorf("%s: %d steps, want %d", window, n, steps)
		}
	}
}

// The windows of storage and pipeline do not depend on the range asked for.
func TestSystemStats_windows(t *testing.T) {
	fx := newFixture(t) // 2026-12-24 10:00
	at := func(day, h, m int) time.Time { return time.Date(2026, 12, day, h, m, 0, 0, time.UTC) }
	add := func(at time.Time, bytes int64) {
		s := store.StatSample{Time: at, BatchesOK: 1}
		if bytes > 0 {
			s.StoreBytes = &bytes
		}
		fx.addSample(t, s, nil)
	}
	add(at(-6, 23, 50), 1) // 24 November, one day too old
	add(at(-5, 0, 0), 2)
	add(at(22, 9, 0), 3)
	add(at(22, 9, 10), 4)
	add(at(22, 9, 20), 0)  // not read
	add(at(23, 10, 0), 0)  // ended 23 h 50 min ago, but began 24 h ago
	add(at(23, 10, 10), 0) // the first of the last 24 hours
	add(at(24, 9, 50), 5)
	want := []storageDay{{logTime(at(-5, 0, 0)), 2}, {logTime(at(22, 9, 10)), 4}, {logTime(at(24, 9, 50)), 5}}
	for window := range statsWindows {
		got := fx.system(t, window)
		if !slices.Equal(got.Storage, want) {
			t.Errorf("%s: storage = %v, want %v", window, got.Storage, want)
		}
		if got.Pipeline.BatchesAccepted != 2 {
			t.Errorf("%s: %d batches in 24 hours, want 2", window, got.Pipeline.BatchesAccepted)
		}
	}
}

func TestSystemStats_databaseDown(t *testing.T) {
	fx := newFixture(t)
	if err := fx.store.Close(); err != nil {
		t.Fatal(err)
	}
	if rec := fx.adminGet(systemPath + "?range=24h"); rec.Code != http.StatusInternalServerError {
		t.Errorf("without the database = %d, want 500", rec.Code)
	}
}

// nullable are the paths the UI's types allow null at.
var nullable = []string{".logStore", ".agents[].lastSeen", ".samplesSince", ".delay[].p50Ms", ".delay[].p95Ms",
	".delayTotal.p50Ms", ".delayTotal.p95Ms"}

// sameShape compares two decoded answers: keys and kinds, of an array the first element.
func sameShape(t *testing.T, path string, fixture, answer any) {
	t.Helper()
	if fixture == nil || answer == nil {
		if !slices.Contains(nullable, path) {
			t.Errorf("%s is null: fixture %v, answer %v", path, fixture, answer)
		}
		return
	}
	if f, a := reflect.TypeOf(fixture), reflect.TypeOf(answer); f != a {
		t.Errorf("%s: fixture has a %s, the answer a %s", path, f, a)
		return
	}
	switch f := fixture.(type) {
	case map[string]any:
		a := answer.(map[string]any)
		want, got := slices.Sorted(maps.Keys(f)), slices.Sorted(maps.Keys(a))
		if !slices.Equal(want, got) {
			t.Errorf("%s: fixture has the keys %v, the answer %v", path, want, got)
			return
		}
		for _, k := range want {
			sameShape(t, path+"."+k, f[k], a[k])
		}
	case []any:
		a := answer.([]any)
		if len(f) == 0 || len(a) == 0 {
			t.Errorf("%s: %d elements in the fixture, %d in the answer: nothing to compare", path, len(f), len(a))
			return
		}
		sameShape(t, path+"[]", f[0], a[0])
	}
}

// The UI is built against the fixtures: the hub's answers must look like them.
func TestFixtures(t *testing.T) {
	var m *meter.Meter
	cache := NewStoreInfoCache(func(context.Context) (logdb.StoreInfo, error) { return logdb.StoreInfo{Version: "v1"}, nil }, time.Now)
	cache.Refresh(t.Context())
	fx, s := volumeFixture(t, withMeter(&m), withNotify(nil, pushover), func(d *Deps) { d.StoreInfo = cache })
	s.apps, s.hosts = []logdb.Total{{Name: "flow"}}, []logdb.Total{{Name: "web1"}}
	fx.hello(t, hostToken, validHello())
	size := int64(1)
	// In the range's first step: the first elements are what is compared.
	fx.addSample(t, store.StatSample{Time: fx.now.Add(-day + 30*time.Minute), BatchesOK: 1, Lines: 1, StoreBytes: &size}, map[int]int64{0: 1})
	m.Accepted(meter.Tally{Lines: 1})
	for name, path := range map[string]string{"stats-volume": volumePath + "?range=24h", "stats-system": systemPath + "?range=24h",
		"notifications": notificationsPath} {
		t.Run(name, func(t *testing.T) {
			raw, err := os.ReadFile("../../../ui/src/test/fixtures/" + name + ".json")
			if err != nil {
				t.Fatal(err)
			}
			var want, got any
			if err := json.Unmarshal(raw, &want); err != nil {
				t.Fatal(err)
			}
			fx.admin(t, path, &got)
			sameShape(t, "", want, got)
		})
	}
}
