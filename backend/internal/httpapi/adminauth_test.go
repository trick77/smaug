package httpapi_test

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/trick77/smaug/internal/httpapi"
)

func okHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
}

func TestRequireAdmin(t *testing.T) {
	for _, tc := range []struct {
		name   string
		auth   string
		cookie *http.Cookie
		want   int
	}{
		{"no credential", "", nil, http.StatusUnauthorized},
		{"no Bearer prefix", "s3cret", nil, http.StatusUnauthorized},
		{"wrong Bearer", "Bearer wrong", nil, http.StatusUnauthorized},
		{"right Bearer", "Bearer s3cret", nil, http.StatusOK},
		{"valid session", "", httpapi.NewSessionCookieForTest("s3cret", ""), http.StatusOK},
		// Rotating the admin token signs every browser out.
		{"session from another token", "", httpapi.NewSessionCookieForTest("old-token", ""), http.StatusUnauthorized},
	} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts", nil)
		if tc.auth != "" {
			req.Header.Set("Authorization", tc.auth)
		}
		if tc.cookie != nil {
			req.AddCookie(tc.cookie)
		}
		rec := httptest.NewRecorder()
		httpapi.RequireAdmin("s3cret", false, okHandler()).ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("%s: status = %d, want %d", tc.name, rec.Code, tc.want)
		}
		// A rejection must not be cached: the next request may carry a valid credential.
		if tc.want != http.StatusOK && rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: rejection is cacheable", tc.name)
		}
	}
}

// The fail-open case: an empty configured token would otherwise match the empty bearer of a request that sent none.
func TestRequireAdminWithNoConfiguredTokenDeniesEverything(t *testing.T) {
	h := httpapi.RequireAdmin("", false, okHandler())
	for _, header := range []string{"", "Bearer "} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/hosts", nil)
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		req.AddCookie(httpapi.NewSessionCookieForTest("", ""))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("Authorization %q: status = %d, want 401", header, rec.Code)
		}
	}
}

// A browser handed a bare 401 on a page would see a dead end; it goes to the sign-in page and remembers where it
// was headed.
func TestRequireAdminRedirectsAPageRequestToLogin(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/m/abc?x=1", nil)
	req.Header.Set("Sec-Fetch-Mode", "navigate")
	rec := httptest.NewRecorder()
	httpapi.RequireAdmin("s3cret", true, okHandler()).ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
		t.Fatalf("status = %d %q, want 303 /login", rec.Code, rec.Header().Get("Location"))
	}
	var next *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == "app_next" {
			next = c
		}
	}
	if next == nil {
		t.Fatal("no app_next cookie")
	}
	if v, _ := url.QueryUnescape(next.Value); v != "/m/abc?x=1" {
		t.Errorf("app_next = %q, want /m/abc?x=1", v)
	}
	if !next.HttpOnly || !next.Secure || next.SameSite != http.SameSiteLaxMode {
		t.Errorf("app_next attributes = %+v", next)
	}
}

func TestSafeNext(t *testing.T) {
	for in, want := range map[string]string{
		"/findings?level=now":    "/findings?level=now",
		"":                       "/",
		"m/abc":                  "/",
		"//evil.example":         "/",
		"/\\evil.example":        "/",
		"https://evil.example/x": "/",
		"/\t/evil.example":       "/",
	} {
		if got := httpapi.SafeNextForTest(in); got != want {
			t.Errorf("safeNext(%q) = %q, want %q", in, got, want)
		}
	}
}
