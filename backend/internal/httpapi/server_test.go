package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	kitauth "github.com/trick77/ship/kit/auth"
	"github.com/trick77/ship/kit/version"

	"github.com/trick77/smaug/internal/agentwire"
	"github.com/trick77/smaug/internal/enroll"
	"github.com/trick77/smaug/internal/logdb"
	"github.com/trick77/smaug/internal/pattern"
	"github.com/trick77/smaug/internal/store"
)

const (
	adminToken = "0123456789abcdef0123456789abcdef"
	hostToken  = "agt_web1"
)

// fixture is the hub's handler over a real database with one enrolled host, web1.
type fixture struct {
	h     http.Handler
	store *store.Store
	now   time.Time
	// logDB is what the log store's health check answers.
	logDB error
}

func newFixture(t *testing.T, change ...func(*Deps)) *fixture {
	t.Helper()
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	fx := &fixture{store: st, now: time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)}
	if err := st.AddHost(t.Context(), "web1", enroll.Hash(hostToken), fx.now); err != nil {
		t.Fatal(err)
	}
	d := Deps{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Store: st, AdminToken: adminToken,
		Dist:      fstest.MapFS{"index.html": {Data: []byte("<!doctype html><title>Smaug</title>")}},
		PingLogDB: func(context.Context) error { return fx.logDB },
		Now:       func() time.Time { return fx.now }}
	d.Patterns = newRegistry(t, st, d.Now)
	for _, c := range change {
		c(&d)
	}
	fx.h = New(d)
	return fx
}

func newRegistry(t *testing.T, st *store.Store, now func() time.Time) *pattern.Registry {
	t.Helper()
	reg, err := pattern.NewRegistry(t.Context(), st, now)
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

// do sends a request as a caller on this host would (kit's probes answer only loopback peers). headers are name,
// value pairs.
func (fx *fixture) do(method, path, body string, headers ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:40000"
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Add(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	fx.h.ServeHTTP(rec, req)
	return rec
}

// admin reads path with the admin token and decodes the answer into v.
func (fx *fixture) admin(t *testing.T, path string, v any) {
	t.Helper()
	rec := fx.do(http.MethodGet, path, "", "Authorization", "Bearer "+adminToken)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d %s", path, rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), v); err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
}

func (fx *fixture) form(path string, values url.Values, headers ...string) *httptest.ResponseRecorder {
	return fx.do(http.MethodPost, path, values.Encode(),
		append(headers, "Content-Type", "application/x-www-form-urlencoded")...)
}

// cookie is the response's cookie called name, nil without one.
func cookie(rec *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func TestVersionAndMe(t *testing.T) {
	fx := newFixture(t)
	var v map[string]string
	if fx.admin(t, "/api/v1/version", &v); v["version"] != version.String() {
		t.Errorf("version = %v", v)
	}
	var me meResponse
	if fx.admin(t, "/api/v1/me", &me); me != (meResponse{Name: "admin token"}) {
		t.Errorf("Bearer: me = %+v", me)
	}
	for want, c := range map[string]kitauth.Claims{
		"Jan Mueller": {Subject: "sub-jan", PreferredUsername: "jan", Name: "Jan Mueller"},
		"jan":         {Subject: "sub-jan", PreferredUsername: "jan"},
	} {
		rec := fx.do(http.MethodGet, "/api/v1/me", "", "Cookie", ClaimsCookieForTest(adminToken, c).String())
		if !strings.Contains(rec.Body.String(), `"name":"`+want+`"`) {
			t.Errorf("session: me = %d %s, want %q", rec.Code, rec.Body, want)
		}
	}
}

// The log store down makes the hub not ready, never dead: a restart would not bring it back.
func TestProbes(t *testing.T) {
	fx := newFixture(t)
	if rec := fx.do(http.MethodGet, "/readyz", ""); rec.Code != http.StatusOK {
		t.Errorf("/readyz = %d %s", rec.Code, rec.Body)
	}
	fx.logDB = errors.New("down")
	if rec := fx.do(http.MethodGet, "/readyz", ""); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("/readyz without the log store = %d, want 503", rec.Code)
	}
	if rec := fx.do(http.MethodGet, "/healthz", ""); rec.Code != http.StatusOK {
		t.Errorf("/healthz without the log store = %d, want 200", rec.Code)
	}
}

func TestSignedOut(t *testing.T) {
	fx := newFixture(t)
	rec := fx.do(http.MethodGet, "/hosts", "")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
		t.Errorf("a page = %d %q, want 303 /login", rec.Code, rec.Header().Get("Location"))
	}
	if rec.Header().Get("Content-Security-Policy") == "" || rec.Header().Get("X-Request-Id") == "" {
		t.Errorf("headers = %v: security headers or access log not wired", rec.Header())
	}
	for _, path := range []string{"/api/v1/version", "/api/v1/me", "/api/v1/hosts", "/api/v1/nope"} {
		if rec := fx.do(http.MethodGet, path, ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s = %d, want 401", path, rec.Code)
		}
	}
	// The CSP blocks inline scripts: the sign-in page must work without one.
	rec = fx.do(http.MethodGet, "/login", "")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "<script") {
		t.Errorf("/login = %d, or it has a script", rec.Code)
	}
	if body := rec.Body.String(); !strings.Contains(body, "Log in") || strings.Contains(body, "Sign in") {
		t.Errorf("/login = %s, want the wording Log in", body)
	}
}

// The icons and the manifest are fetched without a session; any other file of the UI stays behind the log-in.
func TestSignedOut_publicFiles(t *testing.T) {
	types := map[string]string{"icon.svg": "image/svg+xml", "icon-192.png": "image/png", "icon-512.png": "image/png",
		"icon-maskable-512.png": "image/png", "apple-touch-icon.png": "image/png",
		"site.webmanifest": "application/manifest+json"}
	dist := fstest.MapFS{"index.html": {Data: []byte("INDEX")}, "robots.txt": {Data: []byte("ROBOTS")}}
	for name := range types {
		dist[name] = &fstest.MapFile{Data: []byte("body of " + name)}
	}
	fx := newFixture(t, func(d *Deps) { d.Dist = dist })
	for name, want := range types {
		rec := fx.do(http.MethodGet, "/"+name, "")
		if ct := rec.Header().Get("Content-Type"); rec.Code != http.StatusOK || !strings.HasPrefix(ct, want) ||
			rec.Body.String() != "body of "+name {
			t.Errorf("/%s = %d %q %q, want 200 %s and the file", name, rec.Code, ct, rec.Body, want)
		}
	}
	if rec := fx.do(http.MethodGet, "/robots.txt", ""); rec.Code != http.StatusSeeOther ||
		rec.Header().Get("Location") != "/login" {
		t.Errorf("/robots.txt = %d %q, want 303 /login", rec.Code, rec.Header().Get("Location"))
	}
	page := fx.do(http.MethodGet, "/login", "").Body.String()
	if !strings.Contains(page, `href="/icon.svg"`) || strings.Contains(page, "data:,") {
		t.Errorf("/login = %s, want a link to /icon.svg and no empty icon", page)
	}
}

// The page asks for its picture and fonts before anyone is signed in.
func TestLoginStatic(t *testing.T) {
	fx := newFixture(t)
	page := fx.do(http.MethodGet, "/login", "").Body.String()
	urls := regexp.MustCompile(`url\("([^"]+)"\)`).FindAllStringSubmatch(page, -1)
	if len(urls) != 3 {
		t.Fatalf("the page names %d files, want 3: %v", len(urls), urls)
	}
	for _, m := range urls {
		rec := fx.do(http.MethodGet, m[1], "")
		want := "font/woff2"
		if strings.Contains(m[1], ".webp") {
			want = "image/webp"
		}
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != want || rec.Body.Len() == 0 {
			t.Errorf("%s = %d %q, %d bytes, want 200 %s", m[1], rec.Code, rec.Header().Get("Content-Type"),
				rec.Body.Len(), want)
		}
		if !strings.Contains(m[1], "?v=") || !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
			t.Errorf("%s: Cache-Control %q, want a hashed URL kept for good", m[1], rec.Header().Get("Cache-Control"))
		}
	}
	if rec := fx.do(http.MethodGet, loginStaticPath+"nope.webp", ""); rec.Code != http.StatusNotFound {
		t.Errorf("an unknown file = %d, want 404", rec.Code)
	}
}

func TestAuthDisabled(t *testing.T) {
	fx := newFixture(t, func(d *Deps) { d.AdminToken, d.AuthDisabled = "", true })
	for path, want := range map[string]string{"/": "<title>Smaug", "/hosts": "<title>Smaug",
		"/api/v1/hosts": `"web1"`, "/api/v1/me": `"authDisabled":true`} {
		if rec := fx.do(http.MethodGet, path, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%s = %d %s, want %s", path, rec.Code, rec.Body, want)
		}
	}
	// The agents' own token still counts.
	if rec := fx.do(http.MethodPost, "/api/agent/v1/hello", "{}"); rec.Code != http.StatusUnauthorized {
		t.Errorf("hello without a token = %d, want 401", rec.Code)
	}
}

func TestLogin(t *testing.T) {
	fx := newFixture(t)
	rec := fx.form("/login", url.Values{"token": {"hunter2"}})
	if rec.Code != http.StatusUnauthorized || strings.Contains(rec.Body.String(), "hunter2") ||
		cookie(rec, "app_session") != nil {
		t.Errorf("wrong token = %d, echoed or signed in", rec.Code)
	}
	if rec := fx.form("/login", url.Values{"token": {strings.Repeat("x", maxLoginBodyBytes)}}); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("huge form = %d, want 413", rec.Code)
	}
	rec = fx.form("/login", url.Values{"token": {adminToken}})
	session := cookie(rec, "app_session")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/" || session == nil {
		t.Fatalf("login = %d %q, session %v", rec.Code, rec.Header().Get("Location"), session)
	}
	if rec := fx.do(http.MethodGet, "/", "", "Cookie", session.String()); rec.Code != http.StatusOK {
		t.Errorf("/ with the session = %d", rec.Code)
	}
	if rec := fx.do(http.MethodGet, "/login", "", "Cookie", session.String()); rec.Code != http.StatusSeeOther {
		t.Errorf("/login with the session = %d, want 303", rec.Code)
	}
	rec = fx.form("/logout", nil, "Cookie", session.String())
	if c := cookie(rec, "app_session"); rec.Header().Get("Location") != "/login" || c == nil || c.MaxAge >= 0 {
		t.Errorf("logout = %d, cookie %v", rec.Code, c)
	}
}

// A page opened signed out comes back after sign-in; the sign-in page's own sub-requests leave it alone, and a forged
// cookie cannot send the browser off the host.
func TestLogin_returnPath(t *testing.T) {
	fx := newFixture(t)
	next := cookie(fx.do(http.MethodGet, "/hosts?q=1", "", "Sec-Fetch-Mode", "navigate"), "app_next")
	if next == nil {
		t.Fatal("no app_next cookie")
	}
	if c := cookie(fx.do(http.MethodGet, "/favicon.ico", "", "Sec-Fetch-Mode", "no-cors"), "app_next"); c != nil {
		t.Errorf("/favicon.ico set app_next = %q", c.Value)
	}
	rec := fx.form("/login", url.Values{"token": {adminToken}}, "Cookie", next.String())
	if c := cookie(rec, "app_next"); rec.Header().Get("Location") != "/hosts?q=1" || c == nil || c.MaxAge >= 0 {
		t.Errorf("Location = %q, app_next = %v", rec.Header().Get("Location"), c)
	}
	rec = fx.form("/login", url.Values{"token": {adminToken}}, "Cookie", "app_next="+url.QueryEscape("//evil.example"))
	if rec.Header().Get("Location") != "/" {
		t.Errorf("forged next: Location = %q, want /", rec.Header().Get("Location"))
	}
}

// Behind Traefik the TCP peer is Traefik: a guess at the token must be logged with the address Traefik saw, never one
// the caller put in front of it.
func TestLoggedClientAddress(t *testing.T) {
	for hops, want := range map[int]string{0: "127.0.0.1", 1: "203.0.113.7"} {
		var logs bytes.Buffer
		log := slog.New(slog.NewTextHandler(&logs, nil))
		old := slog.Default()
		slog.SetDefault(log)
		fx := newFixture(t, func(d *Deps) { d.Log, d.TrustedHops = log, hops })
		fx.form("/login", url.Values{"token": {"wrong"}}, "X-Forwarded-For", "198.51.100.1, 203.0.113.7")
		slog.SetDefault(old)
		if out := logs.String(); strings.Count(out, " ip="+want+" ")+strings.Count(out, " ip="+want+"\n") != 2 {
			t.Errorf("%d hops: want %s in both lines:\n%s", hops, want, out)
		}
	}
}

// What an agent does successfully stays below Info, or the hub's own log would feed itself; the rest is logged as ever.
func TestAccessLogLevel(t *testing.T) {
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	var recs []logdb.Record
	fx := newFixture(t, func(d *Deps) { d.Log = log }, keep(&recs))
	for _, tc := range []struct {
		what, path string
		do         func() *httptest.ResponseRecorder
		code       int
		level      string
	}{
		{"hello", agentwire.Path, func() *httptest.ResponseRecorder { return fx.hello(t, hostToken, validHello()) },
			http.StatusNoContent, "DEBUG"},
		{"batch", agentwire.LogsPath, func() *httptest.ResponseRecorder { return fx.post(hostToken, encode(t, batch())) },
			http.StatusOK, "DEBUG"},
		{"unknown agent", agentwire.Path, func() *httptest.ResponseRecorder { return fx.hello(t, "agt_other", validHello()) },
			http.StatusUnauthorized, "INFO"},
		{"bad batch", agentwire.LogsPath, func() *httptest.ResponseRecorder { return fx.post(hostToken, nil) },
			http.StatusBadRequest, "WARN"},
		{"API", "/api/v1/hosts", func() *httptest.ResponseRecorder {
			return fx.do(http.MethodGet, "/api/v1/hosts", "", "Authorization", "Bearer "+adminToken)
		}, http.StatusOK, "INFO"},
	} {
		logs.Reset()
		if rec := tc.do(); rec.Code != tc.code {
			t.Errorf("%s = %d, want %d", tc.what, rec.Code, tc.code)
		}
		out := logs.String()
		if strings.Count(out, "\n") != 1 || !strings.Contains(out, "level="+tc.level+" msg=http_request") ||
			!strings.Contains(out, "path="+tc.path+" ") {
			t.Errorf("%s: want one %s line:\n%s", tc.what, tc.level, out)
		}
	}
}

// The hub's own log is collected too: requests a shutdown cuts off must not leave an error line, a running hub's 5xx
// must.
func TestAccessLogLevel_stopping(t *testing.T) {
	stopped := make(chan struct{})
	close(stopped)
	for _, tc := range []struct {
		what     string
		stopping chan struct{}
		level    string
	}{{"running", make(chan struct{}), "ERROR"}, {"stopping", stopped, "INFO"}} {
		t.Run(tc.what, func(t *testing.T) {
			var logs bytes.Buffer
			log := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
			old := slog.Default()
			slog.SetDefault(log)
			defer slog.SetDefault(old)
			fx := newFixture(t, func(d *Deps) {
				d.Log, d.Stopping = log, tc.stopping
				d.QueryLogs = func(context.Context, logdb.Filter) ([]logdb.Record, error) {
					return nil, context.Canceled
				}
			})
			for _, req := range []struct {
				what string
				do   func() *httptest.ResponseRecorder
				code int
			}{
				{"log store", func() *httptest.ResponseRecorder { return fx.adminGet(logsPath()) },
					http.StatusServiceUnavailable},
				{"agent", func() *httptest.ResponseRecorder { return fx.post(hostToken, encode(t, batch())) },
					http.StatusServiceUnavailable},
				{"cut off", func() *httptest.ResponseRecorder {
					ctx, cancel := context.WithCancel(t.Context())
					cancel()
					r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/hosts", nil)
					r.Header.Set("Authorization", "Bearer "+adminToken)
					rec := httptest.NewRecorder()
					fx.h.ServeHTTP(rec, r)
					return rec
				}, http.StatusInternalServerError},
			} {
				logs.Reset()
				if rec := req.do(); rec.Code != req.code {
					t.Errorf("%s = %d, want %d", req.what, rec.Code, req.code)
				}
				out := logs.String()
				if !strings.Contains(out, "level="+tc.level+" msg=http_request") {
					t.Errorf("%s: want the access line at %s:\n%s", req.what, tc.level, out)
				}
				if tc.level != "ERROR" && strings.Contains(out, "level=ERROR") {
					t.Errorf("%s: a line at error:\n%s", req.what, out)
				}
				if req.what == "cut off" && !strings.Contains(out, `level=INFO msg="request cancelled"`) {
					t.Errorf("%s: want the cause at INFO:\n%s", req.what, out)
				}
			}
		})
	}
}

// A form on a sibling subdomain must not sign the admin out, or sign a browser in with the attacker's token.
func TestLogin_crossOriginPostsRefused(t *testing.T) {
	fx := newFixture(t)
	for site, want := range map[string]int{"same-site": http.StatusForbidden, "cross-site": http.StatusForbidden,
		"same-origin": http.StatusSeeOther} {
		if rec := fx.form("/login", url.Values{"token": {adminToken}}, "Sec-Fetch-Site", site); rec.Code != want {
			t.Errorf("POST /login from %s = %d, want %d", site, rec.Code, want)
		}
	}
}
