package httpapi

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"net/http"
)

// loginStaticPath is where the sign-in page's picture and fonts are served, outside the admin gate: the UI bundle's
// own copies are behind it.
const loginStaticPath = "/login/static/"

//go:embed static
var loginStaticFS embed.FS

// loginStaticTypes is the files served and their types, spelled out: Go knows no .woff2 of its own and would ask the
// system's MIME table, which the image does not have.
var loginStaticTypes = map[string]string{
	"sign-in.webp": "image/webp",
	"sans.woff2":   "font/woff2",
	"serif.woff2":  "font/woff2",
}

// loginStatic holds the sign-in page's files.
type loginStatic struct {
	files map[string][]byte
	// urls is each file's address with its content hash, so a browser may keep it for good and still sees a new one.
	urls map[string]string
}

func newLoginStatic() loginStatic {
	s := loginStatic{files: map[string][]byte{}, urls: map[string]string{}}
	for name := range loginStaticTypes {
		data, err := loginStaticFS.ReadFile("static/" + name)
		if err != nil {
			panic(err) // embedded at build time; this is a programmer error
		}
		sum := sha256.Sum256(data)
		s.files[name] = data
		s.urls[name] = loginStaticPath + name + "?v=" + hex.EncodeToString(sum[:6])
	}
	return s
}

func (s loginStatic) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("file")
	data, ok := s.files[name]
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", loginStaticTypes[name])
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	_, _ = w.Write(data) // the client is gone
}
