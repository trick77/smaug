package httpapi

import (
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/trick77/ship/kit/httpx"
	kitsecret "github.com/trick77/ship/kit/secret"
)

// nextCookieName holds the page a signed-out browser asked for, so sign-in can send it back there.
const nextCookieName = "app_next"

// nextTTL bounds how long a remembered page survives an abandoned sign-in.
const nextTTL = 10 * time.Minute

// RequireAdmin gates the API and the UI on BACKEND_ADMIN_TOKEN. One credential, two carriers: an Authorization:
// Bearer header for curl and scripts, or a session cookie minted at sign-in for the browser.
//
// redirectToLogin is set for the UI mount only. An API client wants a status it can act on; a browser wants
// somewhere to go.
func RequireAdmin(token string, redirectToLogin bool, next http.Handler) http.Handler {
	sessions := NewSessions(token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// An empty configured token must deny everything: config.Load rejects one, but Deps is a struct literal away
		// from bypassing that. secret.Match refuses an empty want on its own; the session path needs the guard here.
		// httpx.Bearer is the one definition of a valid header: a bare `Authorization: <token>` is no bearer.
		presented, _ := httpx.Bearer(r)
		if token != "" && (kitsecret.Match(presented, token) || validSession(sessions, r)) {
			next.ServeHTTP(w, r)
			return
		}

		// Never cached: the next request may carry a valid credential, and a cached rejection would survive the
		// sign-in.
		w.Header().Set("Cache-Control", "no-store")
		if redirectToLogin {
			if isNavigation(r) {
				// Escaped: a query may hold bytes a cookie value cannot (";", ",", a quote), which net/http would drop.
				http.SetCookie(w, nextCookie(url.QueryEscape(r.URL.RequestURI()), int(nextTTL/time.Second)))
			}
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		httpx.WriteError(w, http.StatusUnauthorized, "unauthorized")
	})
}

// isNavigation reports whether r is a top-level page load: the sign-in page's own sub-requests (a favicon, a prefetch)
// would otherwise overwrite the page the user asked for. Accept text/html stands in where Sec-Fetch-Mode is missing.
func isNavigation(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	if mode := r.Header.Get("Sec-Fetch-Mode"); mode != "" {
		return mode == "navigate"
	}
	return strings.Contains(r.Header.Get("Accept"), "text/html")
}

// nextCookie is the return-path cookie; maxAge -1 clears it.
func nextCookie(value string, maxAge int) *http.Cookie {
	return &http.Cookie{Name: nextCookieName, Value: value, Path: "/", MaxAge: maxAge, HttpOnly: true, Secure: true,
		SameSite: http.SameSiteLaxMode}
}

// takeNext reads the return path, clears its cookie and returns where sign-in should send the browser.
func takeNext(w http.ResponseWriter, r *http.Request) string {
	c, err := r.Cookie(nextCookieName)
	if err != nil {
		return "/"
	}
	http.SetCookie(w, nextCookie("", -1))
	v, err := url.QueryUnescape(c.Value)
	if err != nil {
		return "/"
	}
	return safeNext(v)
}

// safeNext returns s when it is a path on this host, else "/". The cookie is set by RequireAdmin, but a cookie is
// client input: "//evil.example" and "/\evil.example" are protocol-relative to a browser, and anything carrying a
// scheme or host would turn sign-in into an open redirect. Control bytes are refused too: a browser strips a tab or
// newline from a URL, which would turn "/\t/evil.example" into "//evil.example".
func safeNext(s string) string {
	if !strings.HasPrefix(s, "/") || strings.HasPrefix(s, "//") || strings.HasPrefix(s, "/\\") ||
		strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return "/"
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil {
		return "/"
	}
	return s
}
