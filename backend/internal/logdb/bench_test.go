package logdb

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func BenchmarkInsert(b *testing.B) {
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
	}))
	defer srv.Close()
	ts := time.Date(2026, 12, 24, 10, 0, 0, 123456789, time.UTC)
	recs := make([]Record, 5000)
	var size int64
	for i := range recs {
		recs[i] = Record{Time: ts.Add(time.Duration(i) * time.Microsecond), Msg: fmt.Sprintf("request %d <served> & logged", i),
			Fields: map[string]string{
				"host": "web1", "container": fmt.Sprintf("app-%d", i%8), "container_id": fmt.Sprintf("%064x", i%8),
				"image": "ghcr.io/example/app:1.4.2", "stream": "stdout", "format": "ecs", "log.level": "info",
				"service.name": "app", "labels.request_id": fmt.Sprintf("%016x", uint64(i)*0x9e3779b97f4a7c15),
				"labels.path": fmt.Sprintf("/api/v1/items/%d", i), "labels.status": "200", "labels.duration_ms": fmt.Sprint(i % 977),
			}}
		size += int64(len(recs[i].Msg))
		for k, v := range recs[i].Fields {
			size += int64(len(k) + len(v))
		}
	}
	c := New(srv.URL)
	b.ReportAllocs()
	b.SetBytes(size)
	for b.Loop() {
		if err := c.Insert(b.Context(), []string{"host", "container"}, recs); err != nil {
			b.Fatal(err)
		}
	}
}
