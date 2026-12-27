package ingest

import (
	"fmt"
	"testing"
	"time"

	"github.com/trick77/smaug/internal/agentwire"
)

func BenchmarkConvert(b *testing.B) {
	cs := make([]agentwire.ContainerLines, 8)
	for i := range cs {
		cs[i] = container(fmt.Sprintf("c%d", i))
	}
	var size int64
	for i := range agentwire.BatchLines {
		ts := t0.Add(time.Duration(i) * time.Microsecond)
		text := fmt.Sprintf(`{"@timestamp":%q,"log.level":"info","message":"request %d served","ecs.version":"1.6.0",`+
			`"service.name":"flow","labels":{"request_id":"%016x","http":{"method":"GET","path":"/api/v1/items/%d",`+
			`"status":200},"duration_ms":%d.5,"cached":true}}`, ts.Format(time.RFC3339Nano), i,
			uint64(i)*0x9e3779b97f4a7c15, i, i%977)
		if i%10 == 9 {
			text = fmt.Sprintf("10:00:00 INFO worker %d: fetched %d rows", i%7, i)
		}
		size += int64(len(text))
		c := &cs[i%len(cs)]
		c.Lines = append(c.Lines, line(ts, 0, text))
	}
	benchConvert(b, batch(cs...), size)
}

// Lines of containers without the common format, a third of them an access log's: no level to be found.
func BenchmarkConvert_raw(b *testing.B) {
	c := container("c")
	var size int64
	for i := range agentwire.BatchLines {
		text := fmt.Sprintf(`192.0.2.%d - - [02/Jan/2026:03:04:05 +0000] "GET /api/v1/items/%d HTTP/1.1" 200 512 "-" "Mozilla/5.0" %d "web@docker" "http://192.0.2.1:8080" 3ms`,
			i%250, i, i)
		switch i % 3 {
		case 1:
			text = fmt.Sprintf(`time=2026-01-02T03:04:05.708Z level=WARN msg="call %d failed" kind=embed error="status 401"`, i)
		case 2:
			text = fmt.Sprintf("2026-01-02 03:04:05.552 UTC [%d] LOG:  checkpoint complete: wrote %d buffers", 1000+i%7, i)
		}
		size += int64(len(text))
		c.Lines = append(c.Lines, line(t0.Add(time.Duration(i)*time.Microsecond), 0, text))
	}
	benchConvert(b, batch(c), size)
}

func benchConvert(b *testing.B, in agentwire.Batch, size int64) {
	b.Helper()
	b.ReportAllocs()
	b.SetBytes(size)
	for b.Loop() {
		if res := Convert("host", in, nil); res.Stored != agentwire.BatchLines {
			b.Fatalf("%d records, want %d", res.Stored, agentwire.BatchLines)
		}
	}
}
