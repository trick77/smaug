// Package httpapi is the hub's HTTP surface: the JSON API under /api, kit's probes, and the embedded UI on every
// other path.
package httpapi

import (
	"context"
	"io/fs"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	kitauth "github.com/trick77/ship/kit/auth"
	"github.com/trick77/ship/kit/httpx"
	"github.com/trick77/ship/kit/version"

	"github.com/trick77/smaug/internal/agentwire"
	"github.com/trick77/smaug/internal/store"
	"github.com/trick77/smaug/web"
)

// Deps is what the handler serves from.
type Deps struct {
	Log *slog.Logger
	// Dist is the built UI.
	Dist  fs.FS
	Store *store.Store
	// PingLogDB is the log store's health check, part of /readyz.
	PingLogDB func(context.Context) error
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// AdminToken guards /api/v1/ and the UI, as a Bearer header or through the session cookie it signs; "" denies
	// every request there.
	AdminToken string
	// AuthDisabled takes that guard away, for local development (config.Load refuses it with a public URL).
	AuthDisabled bool
	// OIDC is the browser sign-in through the identity provider, read per request: discovery may succeed only after
	// start. A nil pointer or an empty one offers the admin token only.
	OIDC *atomic.Pointer[kitauth.OIDC]
	// TrustedHops is the number of proxies in front, for the logged client address: with 0 X-Forwarded-For is ignored,
	// since any caller could forge it.
	TrustedHops int
}

// api holds the handlers' dependencies.
type api struct{ d Deps }

// New returns the hub's root handler.
//
// Every route is reachable from the internet through Traefik, so the credential each one answers to is decided here:
// the probes and the agent API (its own token) sit outside the admin gate, the sign-in routes too (gating them would
// loop), everything else needs a session or the admin token as Bearer.
//
// The access log is outermost, so a panic's line and its 500 carry the request id; the security headers sit outside
// Recover, so a 500 keeps them too. The probes are not logged.
func New(d Deps) http.Handler {
	if d.Now == nil {
		d.Now = time.Now
	}
	a := &api{d: d}

	apiMux := http.NewServeMux()
	apiMux.HandleFunc("GET /api/v1/version", func(w http.ResponseWriter, _ *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"version": version.String()})
	})
	apiMux.HandleFunc("GET /api/v1/me", a.me)
	apiMux.HandleFunc("GET /api/v1/hosts", a.hosts)

	mux := http.NewServeMux()
	// Liveness stays green without the log store: restarting the hub does not bring it back.
	httpx.Health(mux, d.Log, httpx.Check{Name: "database", Run: d.Store.Ping},
		httpx.Check{Name: "logstore", Run: d.PingLogDB})
	// The agent authenticates by its host's own token, never by the admin credential.
	mux.HandleFunc("POST "+agentwire.Path, a.postHello)

	ui := web.Handler(d.Dist)
	if d.AuthDisabled {
		mux.Handle("/api/v1/", apiMux)
		mux.Handle("/", ui)
	} else {
		login := NewLoginHandler(d.AdminToken, d.OIDC, d.TrustedHops)
		for _, route := range []string{"GET /login", "POST /login", "POST /logout", "GET /auth/login",
			"GET /auth/callback"} {
			mux.Handle(route, login)
		}
		// The API answers 401 to a caller without a credential; the UI sends the browser to the sign-in page, which
		// returns it to the page it asked for.
		mux.Handle("/api/v1/", RequireAdmin(d.AdminToken, false, apiMux))
		mux.Handle("/", RequireAdmin(d.AdminToken, true, ui))
	}

	// CrossOrigin: SameSite=Lax still sends the session cookie on a form POST from a sibling subdomain, so a
	// cross-origin browser mutation is refused everywhere, /login and /logout included. An agent sends neither
	// Sec-Fetch-Site nor Origin and passes. MaxBody bounds body reads at the largest body a route takes.
	return httpx.Chain(mux,
		httpx.AccessLog(d.Log, httpx.AccessLogOptions{RoutineLevel: slog.LevelInfo,
			ClientIP: func(r *http.Request) string { return httpx.ClientIP(r, d.TrustedHops) }}),
		httpx.SecurityHeaders(httpx.DefaultCSP),
		httpx.Recover(d.Log),
		httpx.CrossOrigin,
		httpx.MaxBody(agentwire.MaxBody),
	)
}

// failed logs err and answers 500.
func failed(w http.ResponseWriter, r *http.Request, err error) {
	httpx.ServerError(w, r, err, "internal error")
}
