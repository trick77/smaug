package collect

import (
	"bufio"
	"bytes"
	"fmt"
	"testing"
	"time"

	"github.com/trick77/smaug/internal/agentwire"
)

// benchECS is a log line as kit's ECS handler writes it, some 300 bytes.
func benchECS(i int, message string) string {
	return fmt.Sprintf(`{"@timestamp":%q,"log.level":"info","message":%q,"ecs.version":"1.6.0","service.name":"flow",`+
		`"service.version":"0.42.1","labels":{"request_id":"%016x","method":"GET","path":"/api/v1/sessions/%d",`+
		`"status":200,"duration_ms":%d,"client_ip":"192.0.2.%d"}}`,
		at(i).Format(time.RFC3339Nano), message, uint64(i)*0x9e3779b97f4a7c15, i, i%977, i%250)
}

func BenchmarkRedact(b *testing.B) {
	for _, bc := range []struct{ name, text string }{
		{"ecs_clean", benchECS(4711, "request served from the session cache")},
		{"ecs_secret", benchECS(4711, "dial postgres://user:pw@host/db failed")},
		{"text_clean", "2026-12-24 10:00:00 INFO worker 7: fetched 1234 rows in 56 ms, next run in 30 s"},
		{"query_clean", `192.0.2.7 - - [27/Dec/2026:06:47:08 +0000] "GET /calendar?page=2&start=2026-12-01&end=2026-12-31 HTTP/2.0" 200 393 "-" "-"`},
		{"query_secret", `192.0.2.7 - - [27/Dec/2026:06:47:08 +0000] "GET /calendar?page=2&apikey=9f3c51&end=2026-12-31 HTTP/2.0" 200 393 "-" "-"`},
		// The backend's URL alone sends every line of Traefik through the regexps.
		{"traefik", `192.0.2.7 - - [27/Dec/2026:06:47:08 +0000] "GET /calendar?page=2&apikey=9f3c51 HTTP/2.0" 200 393 "-" "-" 1 "x@docker" "http://192.0.2.8:8080" 1ms`},
	} {
		b.Run(bc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(bc.text)))
			for b.Loop() {
				redact(bc.text)
			}
		})
	}
}

func BenchmarkMessage(b *testing.B) {
	const lines = 5000
	var stream []byte
	for i := range lines {
		stream = append(stream, frame(byte(frameStdout+i%2),
			msg{ts: at(i), text: benchECS(i, fmt.Sprintf("request %d served", i)) + "\n"}.stamped())...)
	}
	b.ReportAllocs()
	b.SetBytes(int64(len(stream)))
	for b.Loop() {
		n := 0
		m := &message{emit: func(agentwire.Line) error { n++; return nil }}
		if err := readFramed(bufio.NewReaderSize(bytes.NewReader(stream), readBuffer), m); err != nil || n != lines {
			b.Fatalf("%d lines, %v, want %d", n, err, lines)
		}
	}
}
