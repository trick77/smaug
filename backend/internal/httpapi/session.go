package httpapi

import (
	"net/http"
	"time"

	kitauth "github.com/trick77/ship/kit/auth"
)

// sessionCookieName is the cookie the UI authenticates with. The API accepts a Bearer header instead; a browser
// cannot send one on a form post.
const sessionCookieName = "app_session"

// sessionTTL bounds how long a browser stays signed in. A month, because nothing renews it: the cookie is minted once
// and never re-issued on use, so the TTL is the whole session. The provider cannot set it for us: the code flow ends
// at the callback and Smaug requests no refresh token. Rotating BACKEND_ADMIN_TOKEN still invalidates every session
// at once, which is what keeps a long window affordable; API tokens made in one outlive it and are revoked on their own.
const sessionTTL = 30 * 24 * time.Hour

// adminTokenSubject is the identity of a session minted from the admin token rather than by a person.
const adminTokenSubject = "admin-token"

// NewSessions signs session cookies with a key derived from the admin token: no second secret to manage, and changing
// BACKEND_ADMIN_TOKEN invalidates every session issued under the old one. There is no session table and no
// server-side state. Secure, because Smaug sits behind Traefik's TLS entrypoint and publishes no plain-HTTP port.
func NewSessions(adminToken string) *kitauth.Sessions {
	s, err := kitauth.NewSessions(kitauth.SessionConfig{
		Name:   sessionCookieName,
		Key:    kitauth.DeriveKey(adminToken, "app-session"),
		TTL:    sessionTTL,
		Secure: true,
	})
	if err != nil {
		// Unreachable: the name is fixed and DeriveKey returns 32 bytes.
		panic("httpapi: session config: " + err.Error())
	}
	return s
}

// validSession reports whether the request carries an unexpired, correctly signed session cookie, whichever
// credential minted it.
func validSession(s *kitauth.Sessions, r *http.Request) bool {
	_, ok := s.Read(r)
	return ok
}
