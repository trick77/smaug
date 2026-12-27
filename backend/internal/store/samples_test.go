package store

import (
	"fmt"
	"reflect"
	"testing"
	"time"
)

func addSamples(t *testing.T, s *Store, sms ...StatSample) {
	t.Helper()
	for _, sm := range sms {
		if err := s.AddStatSample(t.Context(), sm); err != nil {
			t.Fatalf("AddStatSample: %v", err)
		}
	}
}

func wantSamples(t *testing.T, s *Store, from, to time.Time, want ...StatSample) {
	t.Helper()
	got, err := s.StatSamples(t.Context(), from, to)
	if err != nil {
		t.Fatalf("StatSamples: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("StatSamples = %+v, want %+v", got, want)
	}
}

func TestAddStatSample_adds(t *testing.T) {
	s, end := open(t), now.Add(time.Second)
	size, bigger := int64(1000), int64(2000)
	first := StatSample{Time: now, BatchesOK: 1, BatchesRefused: 2, Lines: 3, Duplicates: 4, ECS: 5, Raw: 6, Masked: 7,
		NotifySent: 8, NotifyFailed: 9, Requests: 10, DelayCounts: []int64{1, 0, 2, 0, 0, 0, 0, 0, 0, 0, 0, 5}, StoreBytes: &size}
	addSamples(t, s, first)
	wantSamples(t, s, now, end, first)

	// A shorter array, then a longer one; no size keeps the stored one.
	addSamples(t, s, StatSample{Time: now, BatchesOK: 10, BatchesRefused: 20, Lines: 30, Duplicates: 40, ECS: 50, Raw: 60,
		Masked: 70, NotifySent: 80, NotifyFailed: 90, Requests: 100, DelayCounts: []int64{10, 20}})
	sum := StatSample{Time: now, BatchesOK: 11, BatchesRefused: 22, Lines: 33, Duplicates: 44, ECS: 55, Raw: 66,
		Masked: 77, NotifySent: 88, NotifyFailed: 99, Requests: 110, DelayCounts: []int64{11, 20, 2, 0, 0, 0, 0, 0, 0, 0, 0, 5},
		StoreBytes: &size}
	wantSamples(t, s, now, end, sum)
	addSamples(t, s, StatSample{Time: now, DelayCounts: []int64{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 0, 7}, StoreBytes: &bigger})
	sum.DelayCounts, sum.StoreBytes = []int64{11, 20, 2, 0, 0, 0, 0, 0, 0, 0, 1, 5, 7}, &bigger
	wantSamples(t, s, now, end, sum)
	addSamples(t, s, StatSample{Time: now})
	wantSamples(t, s, now, end, sum)
}

func TestStatSamples_rangeAndPrune(t *testing.T) {
	s, ctx := open(t), t.Context()
	if _, ok, err := s.OldestStatSample(ctx); ok || err != nil {
		t.Errorf("OldestStatSample of none = %v, %v", ok, err)
	}
	sms := make([]StatSample, 4)
	for i := range sms {
		sms[i] = StatSample{Time: now.Add(time.Duration(i) * 10 * time.Minute), Lines: int64(i), DelayCounts: []int64{}}
	}
	addSamples(t, s, sms[2], sms[0], sms[3], sms[1])
	wantSamples(t, s, sms[1].Time, sms[3].Time, sms[1], sms[2])
	wantSamples(t, s, sms[1].Time, sms[1].Time)

	wantOldest := func(want time.Time) {
		t.Helper()
		if got, ok, err := s.OldestStatSample(ctx); err != nil || !ok || !got.Equal(want) {
			t.Errorf("OldestStatSample = %v, %v, %v, want %v", got, ok, err, want)
		}
	}
	wantOldest(now)
	if n, err := s.PruneStatSamples(ctx, sms[2].Time); err != nil || n != 2 {
		t.Errorf("PruneStatSamples = %d, %v, want 2", n, err)
	}
	wantOldest(sms[2].Time)
	wantSamples(t, s, now, now.Add(time.Hour), sms[2], sms[3])
}

func TestSchemaVersion(t *testing.T) {
	var name string
	if err := open(t).db.QueryRowContext(t.Context(), `SELECT max(name) FROM schema_migrations`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	var applied int64
	if _, err := fmt.Sscanf(name, "%d_", &applied); err != nil {
		t.Fatal(err)
	}
	if got := SchemaVersion(); got != applied {
		t.Errorf("SchemaVersion = %d, but the newest applied file is %s", got, name)
	}
}
