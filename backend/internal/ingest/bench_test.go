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
	in := batch(cs...)
	b.ReportAllocs()
	b.SetBytes(size)
	for b.Loop() {
		if res := Convert("host", in, nil); res.Stored != agentwire.BatchLines {
			b.Fatalf("%d records, want %d", res.Stored, agentwire.BatchLines)
		}
	}
}
