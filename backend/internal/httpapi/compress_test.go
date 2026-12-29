package httpapi

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/trick77/smaug/internal/agentwire"
	"github.com/trick77/smaug/internal/enroll"
)

func unzip(t *testing.T, body io.Reader) string {
	t.Helper()
	zr, err := gzip.NewReader(body)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestCompressed_routes(t *testing.T) {
	script := strings.Repeat("let a = 1;\n", 500)
	shell := "<!doctype html><title>Smaug</title>" + strings.Repeat("<!-- x -->", 200)
	fx := newFixture(t, func(d *Deps) {
		d.Dist = fstest.MapFS{"index.html": {Data: []byte(shell)}, "assets/app-1.js": {Data: []byte(script)},
			"icon.svg": {Data: []byte("<svg>" + strings.Repeat(" ", 2000) + "</svg>")}}
	})
	for i := range 40 {
		if err := fx.store.AddHost(t.Context(), "host"+strconv.Itoa(i), enroll.Hash(strconv.Itoa(i)), fx.now); err != nil {
			t.Fatal(err)
		}
	}
	auth := []string{"Authorization", "Bearer " + adminToken}
	zipped := append([]string{"Accept-Encoding", "gzip, deflate, br"}, auth...)
	for _, path := range []string{"/api/v1/hosts", "/", "/assets/app-1.js", "/icon.svg"} {
		plain, packed := fx.do("GET", path, "", auth...), fx.do("GET", path, "", zipped...)
		if plain.Code != http.StatusOK || packed.Code != http.StatusOK {
			t.Fatalf("%s: %d plain, %d packed", path, plain.Code, packed.Code)
		}
		if plain.Header().Get("Content-Encoding") != "" || packed.Header().Get("Content-Encoding") != "gzip" {
			t.Errorf("%s: encodings %q and %q", path, plain.Header().Get("Content-Encoding"),
				packed.Header().Get("Content-Encoding"))
		}
		if packed.Header().Get("Content-Length") != "" || packed.Body.Len() >= plain.Body.Len() {
			t.Errorf("%s: length %q, %d bytes of %d", path, packed.Header().Get("Content-Length"),
				packed.Body.Len(), plain.Body.Len())
		}
		for _, rec := range []*httptest.ResponseRecorder{plain, packed} {
			if rec.Header().Get("Vary") != "Accept-Encoding" {
				t.Errorf("%s: Vary %q", path, rec.Header().Values("Vary"))
			}
		}
		if packed.Header().Get("Content-Type") != plain.Header().Get("Content-Type") {
			t.Errorf("%s: type %q, plain %q", path, packed.Header().Get("Content-Type"),
				plain.Header().Get("Content-Type"))
		}
		if got := unzip(t, packed.Body); got != plain.Body.String() {
			t.Errorf("%s: unpacks to other bytes", path)
		}
	}

	// The shell's tag still answers 304.
	tag := fx.do("GET", "/", "", zipped...).Header().Get("ETag")
	if rec := fx.do("GET", "/", "", append([]string{"If-None-Match", tag}, zipped...)...); !strings.HasPrefix(tag, "W/") ||
		rec.Code != http.StatusNotModified || rec.Body.Len() != 0 {
		t.Errorf("tag %q: %d with %d bytes", tag, rec.Code, rec.Body.Len())
	}
	// A range is of the plain bytes.
	rec := fx.do("GET", "/assets/app-1.js", "", append([]string{"Range", "bytes=0-1499"}, zipped...)...)
	if rec.Code != http.StatusPartialContent || rec.Header().Get("Content-Encoding") != "" ||
		rec.Body.String() != script[:1500] {
		t.Errorf("range: %d, encoding %q", rec.Code, rec.Header().Get("Content-Encoding"))
	}
}

func TestCompressed_agentRoutesStayPlain(t *testing.T) {
	rec := newFixture(t).do("GET", agentwire.CursorsPath, "", "Accept-Encoding", "gzip",
		"Authorization", "Bearer "+hostToken)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Encoding") != "" || rec.Header().Get("Vary") != "" {
		t.Errorf("%d, headers %v", rec.Code, rec.Header())
	}
}

func TestCompressed_answers(t *testing.T) {
	long := strings.Repeat("a", compressMin)
	set := func(name, value string, body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set(name, value)
			_, _ = io.WriteString(w, body)
		}
	}
	for name, tc := range map[string]struct {
		h      http.HandlerFunc
		status int
		packed bool
		body   string
	}{
		"text":            {set("Content-Type", "text/plain", long), 200, true, long},
		"sniffed text":    {set("X", "y", long), 200, true, long},
		"short":           {set("Content-Type", "text/plain", long[1:]), 200, false, long[1:]},
		"image":           {set("Content-Type", "image/png", long), 200, false, long},
		"already encoded": {set("Content-Encoding", "br", long), 200, false, long},
		"an error's status": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, long)
		}, 502, true, long},
		"no body": {func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }, 204, false, ""},
		"no call": {func(http.ResponseWriter, *http.Request) {}, 200, false, ""},
		"long in all": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			w.Header().Set("Content-Length", strconv.Itoa(compressMin))
			_, _ = io.WriteString(w, long[:10])
			_, _ = io.WriteString(w, long[10:])
		}, 200, true, long},
	} {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/", nil)
			req.Header.Set("Accept-Encoding", "gzip")
			rec := httptest.NewRecorder()
			compressed(tc.h).ServeHTTP(rec, req)
			got := rec.Body.String()
			packed := rec.Header().Get("Content-Encoding") == "gzip"
			if packed {
				got = unzip(t, rec.Body)
			}
			if rec.Code != tc.status || packed != tc.packed || got != tc.body {
				t.Errorf("%d, packed %v, %d bytes", rec.Code, packed, len(got))
			}
		})
	}
}

func TestCompressed_flushSendsWhatIsWritten(t *testing.T) {
	long := strings.Repeat("a", compressMin)
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	compressed(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, long)
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Error(err)
		}
		zr, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadFull(zr, make([]byte, compressMin)); err != nil {
			t.Errorf("not all of it is there: %v", err)
		}
	})).ServeHTTP(rec, req)
	if !rec.Flushed {
		t.Error("not flushed")
	}
}

func TestCompressed_panicCommitsNothing(t *testing.T) {
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	func() {
		defer func() {
			if recover() == nil {
				t.Error("the panic was swallowed")
			}
			rec.WriteHeader(http.StatusInternalServerError)
		}()
		compressed(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			panic("boom")
		})).ServeHTTP(rec, req)
	}()
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status %d", rec.Code)
	}
}

func TestAcceptsGzip(t *testing.T) {
	for header, want := range map[string]bool{
		"": false, "gzip": true, "GZIP;q=0.5": true, "br, gzip": true, "deflate, br": false, "gzip;q=0": false,
		"gzip; q=0.0, *": false, "*": true, "*;q=0": false, "*;q=0, gzip": true, "gzip;q=x": false, "identity": false,
	} {
		if got := acceptsGzip([]string{header}); got != want {
			t.Errorf("%q: %v", header, got)
		}
	}
}
