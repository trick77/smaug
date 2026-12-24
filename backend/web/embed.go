// Package web embeds the built UI (web/dist) and serves it as a single-page app.
package web

import (
	"embed"
	"io/fs"
	"net/http"

	"github.com/trick77/ship/kit/spa"
)

// distFS holds the Vite build, or only .gitkeep in a fresh clone (ship check empties it before the UI build; the
// image builds its own).
//
//go:embed all:dist
var distFS embed.FS

// placeholder is what an unbuilt binary answers on the app's routes, with a 503: a Go-only build says so instead of
// serving a blank page.
//
//go:embed placeholder.html
var placeholder []byte

// Dist is the embedded UI build, rooted at dist.
func Dist() fs.FS {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		panic(err) // dist is embedded at build time; this is a programmer error
	}
	return sub
}

// Handler serves d through kit's spa: files as they are, /assets/ cached forever, the shell on every other path
// outside /api, the placeholder there when the UI was not built.
func Handler(d fs.FS) http.Handler {
	return spa.Handler(d, spa.Options{APIPrefix: "/api", Placeholder: placeholder})
}

// SPAHandler serves the embedded UI (Handler on Dist).
func SPAHandler() http.Handler { return Handler(Dist()) }
