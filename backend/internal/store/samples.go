package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"
)

// AddStatSample adds sm to what is stored of its interval: counters and delay counts are summed, StoreBytes replaces
// the stored value unless it is nil. So an interval can be saved in parts, before and after a restart.
func (s *Store) AddStatSample(ctx context.Context, sm StatSample) error {
	delays := []byte("[]") // a nil slice would become null
	if len(sm.DelayCounts) > 0 {
		var err error
		if delays, err = json.Marshal(sm.DelayCounts); err != nil {
			return err
		}
	}
	// One statement that writes, no read before it: see PutCursors.
	_, err := s.db.ExecContext(ctx, `INSERT INTO stat_sample AS old (time, batches_ok, batches_refused, lines, duplicates,
			ecs, raw, masked, notify_sent, notify_failed, requests, delay_counts, store_bytes)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (time) DO UPDATE SET
			batches_ok = old.batches_ok + excluded.batches_ok,
			batches_refused = old.batches_refused + excluded.batches_refused,
			lines = old.lines + excluded.lines,
			duplicates = old.duplicates + excluded.duplicates,
			ecs = old.ecs + excluded.ecs,
			raw = old.raw + excluded.raw,
			masked = old.masked + excluded.masked,
			notify_sent = old.notify_sent + excluded.notify_sent,
			notify_failed = old.notify_failed + excluded.notify_failed,
			requests = old.requests + excluded.requests,
			delay_counts = (SELECT json_group_array(n ORDER BY bucket) FROM (
				SELECT key AS bucket, sum(value) AS n FROM (
					SELECT key, value FROM json_each(old.delay_counts)
					UNION ALL SELECT key, value FROM json_each(excluded.delay_counts))
				GROUP BY key)),
			store_bytes = coalesce(excluded.store_bytes, old.store_bytes)`,
		sm.Time.Unix(), sm.BatchesOK, sm.BatchesRefused, sm.Lines, sm.Duplicates, sm.ECS, sm.Raw, sm.Masked,
		sm.NotifySent, sm.NotifyFailed, sm.Requests, string(delays), sm.StoreBytes)
	return err
}

// StatSamples lists the samples with from <= Time < to, the oldest first.
func (s *Store) StatSamples(ctx context.Context, from, to time.Time) ([]StatSample, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT time, batches_ok, batches_refused, lines, duplicates, ecs, raw, masked,
		notify_sent, notify_failed, requests, delay_counts, store_bytes
		FROM stat_sample WHERE time >= ? AND time < ? ORDER BY time`,
		from.Unix(), to.Unix())
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []StatSample
	for rows.Next() {
		var (
			sm     StatSample
			start  int64
			delays string
		)
		if err := rows.Scan(&start, &sm.BatchesOK, &sm.BatchesRefused, &sm.Lines, &sm.Duplicates, &sm.ECS, &sm.Raw,
			&sm.Masked, &sm.NotifySent, &sm.NotifyFailed, &sm.Requests, &delays, &sm.StoreBytes); err != nil {
			return nil, err
		}
		sm.Time = time.Unix(start, 0).UTC()
		if err := json.Unmarshal([]byte(delays), &sm.DelayCounts); err != nil {
			return nil, fmt.Errorf("delay counts of %s: %w", sm.Time.Format(time.RFC3339), err)
		}
		out = append(out, sm)
	}
	return out, rows.Err()
}

// OldestStatSample is the first sample's Time, false when there is none.
func (s *Store) OldestStatSample(ctx context.Context) (time.Time, bool, error) {
	var start sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT min(time) FROM stat_sample`).Scan(&start)
	if err != nil || !start.Valid {
		return time.Time{}, false, err
	}
	return time.Unix(start.Int64, 0).UTC(), true, nil
}

// PruneStatSamples deletes the samples whose Time is before the given one and returns how many.
func (s *Store) PruneStatSamples(ctx context.Context, before time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM stat_sample WHERE time < ?`, before.Unix())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
