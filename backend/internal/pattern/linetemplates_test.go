package pattern

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// templateLines are lines the UI takes apart by their template (ui/src/lineParts.test.ts).
var templateLines = []string{
	"2026-12-29T14:36:11Z ERROR tls.obtain will retry: [media.example.net] acme: error 429 urn:ietf:params:acme:error:rateLimited",
	"2026-12-29T13:02:40Z WARN http.log.error dial tcp 172.18.0.9:8080: connect: connection refused",
	"import failed: musicbrainz: 503 Service Unavailable (release 7c1e0d52)",
	"probe timed out after 5s target=10.20.0.14 attempt=3",
	"store: write sample: database is locked",
	"session 01a2c20d: sandbox start: context deadline exceeded",
	`Dec 29 08:00:03 scheduler.go:44 ▶ ERROR [Job "sogo_sessions" (a1f3c9d2e7b4)] failed: error creating exec: container not running`,
	`level=warning msg="Health check for container 3f9a1c0be4d2 exceeded timeout (30s)"`,
	"ata3.00: failed command: READ FPDMA QUEUED",
	"[2026-12-29T09:12:02.319+0100] ERR only.murders.in.the.building.s06e06.dv.hdr.2160p.web.h265-cakes.mkv at landof.tv:80 Announce error: Unregistered torrent",
	"2026-12-28T23:30:42.950985Z ERROR obscura::console: ERROR ConsentMode: ConsentManger is not loaded on current page",
	"2026-12-28T23:30:35.979895Z ERROR obscura::console: Dynamic script fetch error: HTTP 401",

	// Runs of whitespace, one plain space each in the template.
	"worker\t7  stopped after 12 retries \n",
	// A variable at the end.
	"could not open /var/lib/app/data.db",
	// Beyond MaxTemplate.
	"batch 17 refused: " + strings.Repeat("the store is busy, ", 40) + "giving up after 3 tries",
	// A fixed piece that stands in the variable text too: 10.0.0.1:80, 42 or 10.0.0.1, 80:42.
	"peer 10.0.0.1:80:42 lost",
	// The same, but only one way makes variables of the rest.
	`open "a: b": 42`,
	// A level's name inside the message.
	"scan 12 done, no ERROR found",
	// One long word.
	"token " + strings.Repeat("abcdefghi_", 30) + " rejected 2 times",
	// Variables with spaces in them.
	`time="2026-12-29T08:00:00Z" level=error msg="disk is full" took 5 ms`,
	"2026/12/29 08:00:00 [error] 31#31: *7 upstream timed out",
}

type lineTemplate struct {
	Line     string `json:"line"`
	Template string `json:"template"`
}

// TestLineTemplates holds the UI's test data against Mask; GOLDEN_UPDATE=1 writes it instead.
func TestLineTemplates(t *testing.T) {
	const update = "GOLDEN_UPDATE=1 go test ./internal/pattern/ -run TestLineTemplates (in backend/), then npm test (in ui/)"
	pairs := make([]lineTemplate, len(templateLines))
	for i, line := range templateLines {
		pairs[i] = lineTemplate{line, Mask(line)}
	}
	var got bytes.Buffer
	enc := json.NewEncoder(&got)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(pairs); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join("..", "..", "..", "ui", "src", "test", "line-templates.json")
	if os.Getenv("GOLDEN_UPDATE") == "1" {
		if err := os.WriteFile(path, got.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v, write it: %s", err, update)
	}
	if bytes.Equal(got.Bytes(), raw) {
		return
	}
	var want []lineTemplate
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatalf("%v, write it again: %s", err, update)
	}
	for i, p := range pairs {
		if i >= len(want) || p != want[i] {
			t.Fatalf("%s differs from entry %d on: %q has the template %q, write it again: %s", path, i, p.Line, p.Template, update)
		}
	}
	t.Fatalf("%s differs, write it again: %s", path, update)
}
