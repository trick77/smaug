package httpapi

import (
	"net/http"

	"github.com/trick77/ship/kit/httpx"
)

// adminTokenName is how a caller holding the admin token is shown: it is a credential, not a person.
const adminTokenName = "admin token"

// meResponse is who the request is signed in as.
type meResponse struct {
	Name string `json:"name"`
	// AuthDisabled: there is no sign-in (local development), so nothing to sign out of.
	AuthDisabled bool `json:"authDisabled"`
}

// me answers who the caller is: the person's full name for an OIDC session (the user name when the provider sends
// none), "admin token" for a session minted from the token or a Bearer request. The gate in front admitted the caller
// by one of the two.
func (a *api) me(w http.ResponseWriter, r *http.Request) {
	if a.d.AuthDisabled {
		httpx.WriteJSON(w, http.StatusOK, meResponse{AuthDisabled: true})
		return
	}
	name := adminTokenName
	if claims, ok := NewSessions(a.d.AdminToken).Read(r); ok && claims.Subject != adminTokenSubject {
		name = claims.Name
		if name == "" {
			name = claims.Username()
		}
	}
	httpx.WriteJSON(w, http.StatusOK, meResponse{Name: name})
}
