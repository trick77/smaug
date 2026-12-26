package agentwire

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

// benchBatch is a full batch of varied ECS lines from 8 containers; always the same.
func benchBatch() Batch {
	verbs := []string{"request served", "cache miss", "session <opened>", "job finished & archived", "retrying upstream"}
	levels := []string{"info", "info", "info", "debug", "warn"}
	b := Batch{Schema: LogsSchema}
	for c := range 8 {
		b.Containers = append(b.Containers, ContainerLines{ID: fmt.Sprintf("%064x", uint64(c+1)*0x9e3779b97f4a7c15),
			Name: fmt.Sprintf("app-%d", c), Image: fmt.Sprintf("ghcr.io/example/app-%d:1.4.2", c), Runtime: "docker"})
	}
	ts := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	mix := uint64(1)
	for i := range BatchLines {
		mix = mix*6364136223846793005 + 1442695040888963407
		ts = ts.Add(time.Duration(mix >> 44))
		c := &b.Containers[i%len(b.Containers)]
		c.Lines = append(c.Lines, Line{TS: ts, Stream: []string{StreamStdout, StreamStderr}[i/8%2], Text: fmt.Sprintf(
			`{"@timestamp":%q,"log.level":%q,"message":"%s %d","ecs.version":"1.6.0","service.name":%q,`+
				`"labels":{"request_id":"%016x","path":"/api/v1/items/%d","status":%d,"duration_ms":%d}}`,
			ts.Format(time.RFC3339Nano), levels[mix>>33%5], verbs[mix>>40%5], i, c.Name, mix, mix>>50, 200+mix>>35%4,
			mix>>54)})
	}
	return b
}

func textBytes(b Batch) (n int64) {
	for _, c := range b.Containers {
		for _, l := range c.Lines {
			n += int64(len(l.Text))
		}
	}
	return n
}

// encodeAt is EncodeBatch with another compression level.
func encodeAt(level int) func(Batch) ([]byte, error) {
	return func(b Batch) ([]byte, error) {
		var buf bytes.Buffer
		zw, err := gzip.NewWriterLevel(&buf, level)
		if err != nil {
			return nil, err
		}
		enc := json.NewEncoder(zw)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(b); err != nil {
			return nil, err
		}
		if err := zw.Close(); err != nil {
			return nil, err
		}
		return buf.Bytes(), nil
	}
}

func BenchmarkEncodeBatch(b *testing.B) {
	batch := benchBatch()
	for _, bc := range []struct {
		name   string
		encode func(Batch) ([]byte, error)
	}{{"default", EncodeBatch}, {"bestspeed", encodeAt(gzip.BestSpeed)}} {
		b.Run(bc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(textBytes(batch))
			var out []byte
			for b.Loop() {
				var err error
				if out, err = bc.encode(batch); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(len(out)), "gzip-bytes")
		})
	}
}

func BenchmarkDecodeBatch(b *testing.B) {
	batch := benchBatch()
	body, err := EncodeBatch(batch)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.SetBytes(textBytes(batch))
	for b.Loop() {
		if got, err := DecodeBatch(bytes.NewReader(body)); err != nil || got.Lines() != BatchLines {
			b.Fatalf("%d lines, %v, want %d", got.Lines(), err, BatchLines)
		}
	}
}
