package httpapi

import (
	"net/http"
	"net/http/httptest"

	kitauth "github.com/trick77/ship/kit/auth"
)

// SafeNextForTest exposes safeNext to the external test package.
func SafeNextForTest(s string) string { return safeNext(s) }

// NewSessionCookieForTest mints the cookie a sign-in would: user "" is a session from the admin token, anything else
// a person's from the provider.
func NewSessionCookieForTest(adminToken, user string) *http.Cookie {
	c := kitauth.Claims{Subject: adminTokenSubject}
	if user != "" {
		c = kitauth.Claims{Subject: "sub-" + user, PreferredUsername: user}
	}
	return ClaimsCookieForTest(adminToken, c)
}

// ClaimsCookieForTest mints the session cookie of a sign-in that yielded c.
func ClaimsCookieForTest(adminToken string, c kitauth.Claims) *http.Cookie {
	rec := httptest.NewRecorder()
	if err := NewSessions(adminToken).Issue(rec, c); err != nil {
		panic(err)
	}
	return rec.Result().Cookies()[0]
}

// SessionUserForTest is the identity a request's session carries, "" for one minted from the admin token, and
// whether the session is valid at all.
func SessionUserForTest(adminToken string, r *http.Request) (string, bool) {
	c, ok := NewSessions(adminToken).Read(r)
	if !ok || c.Subject == adminTokenSubject {
		return "", ok
	}
	return c.Username(), true
}
