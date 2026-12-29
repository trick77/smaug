package web

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/trick77/ship/kit/spa"
)

// uiPublic is what Vite copies to the dist root.
var uiPublic = os.DirFS("../../ui/public")

func serve(h http.Handler, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func TestHandler_unknownRouteGetsTheShell(t *testing.T) {
	h := Handler(fstest.MapFS{"index.html": {Data: []byte("INDEX")}})
	if rec := serve(h, "/products/123"); rec.Code != http.StatusOK || rec.Body.String() != "INDEX" {
		t.Errorf("/products/123 = %d %q, want 200 INDEX", rec.Code, rec.Body.String())
	}
	// A mistyped endpoint stays a 404, not HTML posing as JSON.
	if rec := serve(h, "/api/nope"); rec.Code != http.StatusNotFound {
		t.Errorf("/api/nope = %d, want 404", rec.Code)
	}
}

// A file at the dist root must come back as itself with its own type, never as the shell.
func TestHandler_rootFileIsServedAsItself(t *testing.T) {
	h := Handler(fstest.MapFS{"index.html": {Data: []byte("INDEX")}, "icon.svg": {Data: []byte("<svg/>")}})
	rec := serve(h, "/icon.svg")
	if rec.Code != http.StatusOK || rec.Body.String() != "<svg/>" {
		t.Fatalf("/icon.svg = %d %q, want 200 and the file", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/svg+xml" {
		t.Errorf("/icon.svg Content-Type = %q, want image/svg+xml", ct)
	}
}

func TestHandler_unbuiltServesPlaceholder(t *testing.T) {
	rec := serve(Handler(fstest.MapFS{".gitkeep": {}}), "/")
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "built without its UI") {
		t.Errorf("unbuilt / = %d %q, want 503 and the placeholder", rec.Code, rec.Body.String())
	}
}

func TestPublicFiles(t *testing.T) {
	d := fstest.MapFS{"index.html": {Data: []byte("INDEX")}, "other.txt": {Data: []byte("OTHER")}}
	for _, p := range PublicPaths {
		d[p] = &fstest.MapFile{Data: []byte("body of " + p)}
	}
	h := PublicFiles(d)
	for _, p := range PublicPaths {
		want := "image/png"
		switch {
		case strings.HasSuffix(p, ".svg"):
			want = "image/svg+xml"
		case strings.HasSuffix(p, ".webmanifest"):
			want = "application/manifest+json"
		}
		rec := serve(h, "/"+p)
		if ct := rec.Header().Get("Content-Type"); rec.Code != http.StatusOK || !strings.HasPrefix(ct, want) ||
			rec.Body.String() != "body of "+p {
			t.Errorf("/%s = %d %q %q, want 200 %s and the file", p, rec.Code, ct, rec.Body, want)
		}
	}
	for _, p := range []string{"/other.txt", "/index.html", "/"} {
		if rec := serve(h, p); rec.Code != http.StatusNotFound {
			t.Errorf("%s = %d, want 404", p, rec.Code)
		}
	}
}

func TestPublicPaths_existInTheUI(t *testing.T) {
	for _, p := range PublicPaths {
		if _, err := fs.Stat(uiPublic, p); err != nil {
			t.Errorf("ui/public: %v", err)
		}
	}
}

// An icon the manifest names but PublicPaths does not would get the sign-in page.
func TestManifest(t *testing.T) {
	raw, err := fs.ReadFile(uiPublic, "site.webmanifest")
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Name       string `json:"name"`
		ShortName  string `json:"short_name"`
		StartURL   string `json:"start_url"`
		Scope      string `json:"scope"`
		Display    string `json:"display"`
		Background string `json:"background_color"`
		Theme      string `json:"theme_color"`
		Icons      []struct {
			Src     string `json:"src"`
			Purpose string `json:"purpose"`
		} `json:"icons"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	for _, f := range []struct{ field, got, want string }{
		{"name", m.Name, "Smaug"},
		{"short_name", m.ShortName, "Smaug"},
		{"start_url", m.StartURL, "/"},
		{"scope", m.Scope, "/"},
		{"display", m.Display, "standalone"},
		{"background_color", m.Background, "#1f1f1e"},
		{"theme_color", m.Theme, "#1f1f1e"},
	} {
		if f.got != f.want {
			t.Errorf("%s = %q, want %q", f.field, f.got, f.want)
		}
	}
	maskable := false
	for _, icon := range m.Icons {
		if !slices.Contains(PublicPaths, strings.TrimPrefix(icon.Src, "/")) {
			t.Errorf("icon %s is not in PublicPaths", icon.Src)
		}
		if icon.Src == "/icon-maskable-512.png" {
			maskable = icon.Purpose == "maskable"
		}
	}
	if !maskable {
		t.Errorf("icons = %+v, want /icon-maskable-512.png with purpose maskable", m.Icons)
	}
}

func TestPublicFiles_embedded(t *testing.T) {
	if !spa.Built(Dist()) {
		t.Skip("the UI is not built")
	}
	h := PublicFiles(Dist())
	for _, p := range PublicPaths {
		if rec := serve(h, "/"+p); rec.Code != http.StatusOK || rec.Body.Len() == 0 {
			t.Errorf("/%s = %d, %d bytes, want 200 and the file", p, rec.Code, rec.Body.Len())
		}
	}
}
