// Package httpapi is the hub's HTTP surface: the JSON API under /api, kit's probes, and the embedded UI on every
// other path.
package httpapi

import (
	"context"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	kitauth "github.com/trick77/ship/kit/auth"
	"github.com/trick77/ship/kit/httpx"
	"github.com/trick77/ship/kit/logging"
	"github.com/trick77/ship/kit/version"

	"github.com/trick77/smaug/internal/agentwire"
	"github.com/trick77/smaug/internal/logdb"
	"github.com/trick77/smaug/internal/meter"
	"github.com/trick77/smaug/internal/pattern"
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
	// InsertLogs writes records to the log store, nil only once they are stored. Without it the agents' logs route
	// answers 503.
	InsertLogs func(ctx context.Context, streamFields []string, recs []logdb.Record) error
	// Stopping is closed when the hub begins to shut down; nil is never. From then on no log batch waits for a place:
	// its insert would outlast the drain.
	Stopping <-chan struct{}
	// QueryLogs, LogStreamValues and LogAppNames read the log store. Without them their routes answer 503.
	QueryLogs       func(ctx context.Context, f logdb.Filter) ([]logdb.Record, error)
	LogStreamValues func(ctx context.Context, field string, start, end time.Time) ([]string, error)
	LogAppNames     func(ctx context.Context, start, end time.Time) ([]string, error)
	// Patterns gives each ingested line its pattern. Without it the agents' logs route answers 503, like without a log
	// store.
	Patterns *pattern.Registry
	// SilentPatterns reports whether the new patterns of a host enrolled at a time are never announced; nil is always.
	SilentPatterns func(enrolled time.Time) bool
	// HelloFailed is called when the database's fault lost a hello; nil is nobody.
	HelloFailed func()
	// PatternCounts and PatternHits count the log store's lines per pattern. Without them the routes about patterns and
	// messages answer 503.
	PatternCounts func(ctx context.Context, f logdb.Filter) ([]logdb.PatternCount, error)
	PatternHits   func(ctx context.Context, f logdb.Filter, ids []string, step time.Duration) ([]logdb.PatternBucket, error)
	// PatternLatest reads each pattern's newest line. Without it the problems route answers 503.
	PatternLatest func(ctx context.Context, f logdb.Filter, ids []string) ([]logdb.PatternLine, error)
	// LogHistogram, LogAppStats and LogHasLines count in the log store. Without them their routes answer 503.
	LogHistogram func(ctx context.Context, f logdb.Filter, step time.Duration) ([]logdb.Bucket, error)
	LogAppStats  func(ctx context.Context, start, end time.Time, step time.Duration) ([]logdb.AppStat, error)
	LogHasLines  func(ctx context.Context, start, end time.Time, field string) (bool, error)
	// LogAppTotals and LogHostTotals count a range's lines, most first. Without them or LogHistogram the volume route
	// answers 503.
	LogAppTotals  func(ctx context.Context, start, end time.Time) ([]logdb.Total, error)
	LogHostTotals func(ctx context.Context, start, end time.Time) ([]logdb.Total, error)
	// Meter counts what the agents send; nil counts nothing.
	Meter *meter.Meter
	// StoreInfo is what the log store last said about itself; nil is never read.
	StoreInfo *StoreInfoCache
	// Started is when the hub's process began.
	Started time.Time
	// Notify is the notification channels; nil is none configured.
	Notify *Notifications
	// LogQueryTimeout bounds each read of the log store; 0 is 30 s.
	LogQueryTimeout time.Duration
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

// api holds the handlers' dependencies and the batches in work.
type api struct {
	d     Deps
	slots batchSlots
}

// New returns the hub's root handler.
//
// Every route is reachable from the internet through Traefik, so the credential each one answers to is decided here:
// the probes and the agent API (its own token) sit outside the admin gate, the sign-in routes too (gating them would
// loop) and the icons and manifest (web.PublicPaths), everything else needs a session or the admin token as Bearer; an
// API token opens the reading routes only.
//
// The access log is outermost, so a panic's line and its 500 carry the request id; the security headers sit outside
// Recover, so a 500 keeps them too. The probes are not logged.
func New(d Deps) http.Handler {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.LogQueryTimeout == 0 {
		d.LogQueryTimeout = defaultLogQueryTimeout
	}
	a := &api{d: d}

	// tokenMux has what an API token may do, apiMux everything: a new route is closed to tokens until it is put here.
	apiMux, tokenMux := http.NewServeMux(), http.NewServeMux()
	for _, mux := range []*http.ServeMux{apiMux, tokenMux} {
		mux.HandleFunc("GET /api/v1/version", func(w http.ResponseWriter, _ *http.Request) {
			httpx.WriteJSON(w, http.StatusOK, map[string]string{"version": version.String()})
		})
		mux.HandleFunc("GET /api/v1/hosts", a.hosts)
		mux.HandleFunc("GET /api/v1/logs", a.getLogs)
		mux.HandleFunc("GET /api/v1/logs/facets", a.getLogFacets)
		mux.HandleFunc("GET /api/v1/patterns", a.getPatterns)
		mux.HandleFunc("GET /api/v1/logs/histogram", a.getLogHistogram)
		mux.HandleFunc("GET /api/v1/stats/apps", a.getAppStats)
		mux.HandleFunc("GET /api/v1/stats/messages", a.getMessageStats)
	}
	tokenMux.HandleFunc("/", a.forbiddenToAPIToken)
	apiMux.HandleFunc("GET /api/v1/me", a.me)
	apiMux.HandleFunc("GET /api/v1/tokens", a.getAPITokens)
	apiMux.HandleFunc("POST /api/v1/tokens", a.postAPIToken)
	apiMux.HandleFunc("DELETE /api/v1/tokens/{id}", a.deleteAPIToken)
	apiMux.HandleFunc("PUT /api/v1/hosts/{name}/intermittent", a.putHostIntermittent)
	apiMux.HandleFunc("GET /api/v1/stats/volume", a.getVolumeStats)
	apiMux.HandleFunc("GET /api/v1/stats/system", a.getSystemStats)
	apiMux.HandleFunc("GET /api/v1/settings/notifications", a.getNotifications)
	apiMux.HandleFunc("POST /api/v1/settings/notifications/test", a.testNotifications)
	apiMux.HandleFunc("GET /api/v1/problems", a.getProblems)
	apiMux.HandleFunc("GET /api/v1/problems/count", a.countProblems)
	apiMux.HandleFunc("GET /api/v1/problems/{id}", a.getProblem)
	apiMux.HandleFunc("PUT /api/v1/problems/{id}/state", a.putProblemState)
	apiMux.HandleFunc("POST /api/v1/problems/{id}/group", a.postProblemGroup)
	apiMux.HandleFunc("DELETE /api/v1/problems/{id}/group", a.deleteProblemGroup)

	mux := http.NewServeMux()
	// Liveness stays green without the log store: restarting the hub does not bring it back.
	httpx.Health(mux, d.Log, httpx.Check{Name: "database", Run: d.Store.Ping},
		httpx.Check{Name: "logstore", Run: d.PingLogDB})
	// The agent authenticates by its host's own token, never by the admin credential.
	mux.HandleFunc("POST "+agentwire.Path, a.postHello)
	mux.HandleFunc("POST "+agentwire.LogsPath, a.postLogs)
	mux.HandleFunc("GET "+agentwire.CursorsPath, a.getCursors)

	ui := compressed(web.Handler(d.Dist))
	if d.AuthDisabled {
		mux.Handle("/api/v1/", compressed(apiMux))
		mux.Handle("/", ui)
	} else {
		login := NewLoginHandler(d.AdminToken, d.OIDC, d.TrustedHops)
		for _, route := range []string{"GET /login", "POST /login", "POST /logout", "GET /auth/login",
			"GET /auth/callback", "GET " + loginStaticPath + "{file}"} {
			mux.Handle(route, login)
		}
		public := compressed(web.PublicFiles(d.Dist))
		for _, p := range web.PublicPaths {
			mux.Handle("GET /"+p, public)
		}
		// The API answers 401 to a caller without a credential; the UI sends the browser to the sign-in page, which
		// returns it to the page it asked for.
		mux.Handle("/api/v1/", compressed(a.withAPIToken(tokenMux, RequireAdmin(d.AdminToken, false, apiMux))))
		mux.Handle("/", RequireAdmin(d.AdminToken, true, ui))
	}

	// CrossOrigin: SameSite=Lax still sends the session cookie on a form POST from a sibling subdomain, so a
	// cross-origin browser mutation is refused everywhere, /login and /logout included. An agent sends neither
	// Sec-Fetch-Site nor Origin and passes. MaxBody bounds body reads at the largest body a route takes;
	// only a log batch may be larger than the rest.
	return httpx.Chain(mux,
		either(isAgentPath, accessLog(d, agentLogLevel), accessLog(d, logLevel)),
		httpx.SecurityHeaders(httpx.DefaultCSP),
		httpx.Recover(d.Log),
		httpx.CrossOrigin,
		either(func(r *http.Request) bool { return r.URL.Path == agentwire.LogsPath },
			httpx.MaxBody(agentwire.MaxLogsBody), httpx.MaxBody(agentwire.MaxBody)),
	)
}

// either sends a request through yes when match reports true, else through no.
func either(match func(*http.Request) bool, yes, no func(http.Handler) http.Handler) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		y, n := yes(next), no(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if match(r) {
				y.ServeHTTP(w, r)
				return
			}
			n.ServeHTTP(w, r)
		})
	}
}

func accessLog(d Deps, level func(status int) slog.Level) func(http.Handler) http.Handler {
	// A 5xx of a stopping hub is the shutdown's doing: at error every deploy would be a new problem of Smaug itself.
	capped := func(status int) slog.Level {
		if status >= 500 && closed(d.Stopping) {
			return min(level(status), slog.LevelInfo)
		}
		return level(status)
	}
	return httpx.AccessLog(d.Log, httpx.AccessLogOptions{Level: capped,
		ClientIP: func(r *http.Request) string { return httpx.ClientIP(r, d.TrustedHops) }})
}

func isAgentPath(r *http.Request) bool { return strings.HasPrefix(r.URL.Path, "/api/agent/") }

func logLevel(status int) slog.Level { return httpx.StatusLevel(status, slog.LevelInfo) }

// agentLogLevel hides what agents do successfully: the agent on the hub's host ships the hub's own log too, a line per
// batch would be the next batch, for ever.
func agentLogLevel(status int) slog.Level {
	if status >= 200 && status <= 299 {
		return slog.LevelDebug
	}
	return logLevel(status)
}

// failed logs err and answers 500. A request whose own context ended is the client's or the shutdown's doing, never the
// hub's fault: Info.
func failed(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil {
		slog.InfoContext(r.Context(), "request cancelled", logging.Err(err))
		httpx.WriteError(w, http.StatusInternalServerError, "internal error")
		return
	}
	httpx.ServerError(w, r, err, "internal error")
}
