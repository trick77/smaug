package httpapi_test

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	kitauth "github.com/trick77/ship/kit/auth"

	"github.com/trick77/smaug/internal/httpapi"
)

// b64 is JOSE's base64url without padding.
var b64 = base64.RawURLEncoding

// signJWT signs claims as an RS256 JWT under kid "test", built by hand to keep a JOSE library out of go.mod for tests.
// It runs in the stub's handler goroutine, where t.Fatal must not be called, hence the error.
func signJWT(key *rsa.PrivateKey, claims map[string]any) (string, error) {
	header, err := json.Marshal(map[string]string{"alg": "RS256", "kid": "test", "typ": "JWT"})
	if err != nil {
		return "", err
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	input := b64.EncodeToString(header) + "." + b64.EncodeToString(payload)
	sum := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return input + "." + b64.EncodeToString(sig), nil
}

// jwks is the JSON Web Key Set publishing key's public half under kid "test".
func jwks(key *rsa.PrivateKey) map[string]any {
	return map[string]any{"keys": []map[string]string{{
		"kty": "RSA", "kid": "test", "alg": "RS256", "use": "sig",
		"n": b64.EncodeToString(key.N.Bytes()),
		"e": b64.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
	}}}
}

// provided wraps svc the way the hub holds it.
func provided(svc *kitauth.OIDC) *atomic.Pointer[kitauth.OIDC] {
	p := new(atomic.Pointer[kitauth.OIDC])
	p.Store(svc)
	return p
}

// stubProvider is a minimal but genuine OpenID provider: real RSA signature, real JWKS, real discovery, so the
// handler is pinned against tokens that actually verify.
type stubProvider struct {
	server *httptest.Server
	nonce  func() string
}

func newStubProvider(t *testing.T, clientID string) *stubProvider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("key: %v", err)
	}
	p := &stubProvider{nonce: func() string { return "" }}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                                p.server.URL,
			"authorization_endpoint":                p.server.URL + "/authorize",
			"token_endpoint":                        p.server.URL + "/token",
			"jwks_uri":                              p.server.URL + "/jwks",
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(jwks(key))
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, _ *http.Request) {
		raw, err := signJWT(key, map[string]any{
			"iss":                p.server.URL,
			"sub":                "subject-1",
			"aud":                []string{clientID},
			"exp":                time.Now().Add(time.Hour).Unix(),
			"iat":                time.Now().Unix(),
			"nonce":              p.nonce(),
			"preferred_username": "jan",
		})
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "unused", "token_type": "Bearer", "id_token": raw})
	})
	p.server = httptest.NewServer(mux)
	t.Cleanup(p.server.Close)
	return p
}

// signInServer serves a login handler wired to p over TLS: the flow and session cookies are Secure, and a cookie jar
// returns them over https only.
func signInServer(t *testing.T, p *stubProvider) *httptest.Server {
	t.Helper()
	svc, err := kitauth.NewOIDC(context.Background(), kitauth.OIDCConfig{
		Issuer: p.server.URL, ClientID: "smaug", ClientSecret: "secret",
		RedirectURL:  "https://smaug/auth/callback",
		Scopes:       []string{"openid", "profile", "email"},
		CookiePrefix: "app_", Secure: true,
	})
	if err != nil {
		t.Fatalf("NewOIDC: %v", err)
	}
	srv := httptest.NewTLSServer(httpapi.NewLoginHandler("admin-token", provided(svc), 0))
	t.Cleanup(srv.Close)
	return srv
}

// jarClient is srv's TLS client with a cookie jar, keeping redirects unfollowed.
func jarClient(t *testing.T, srv *httptest.Server) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	c := srv.Client()
	c.Jar = jar
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return c
}

func TestSignInStartRedirectsAndMintsFlowCookies(t *testing.T) {
	srv := signInServer(t, newStubProvider(t, "smaug"))
	resp, err := jarClient(t, srv).Get(srv.URL + "/auth/login")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("status = %d, want 302", resp.StatusCode)
	}
	loc, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		t.Fatalf("parse location: %v", err)
	}
	var state *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == "app_oidc_state" {
			state = c
		}
	}
	// Lax, not Strict: the callback is a top-level navigation from the provider's origin.
	if state == nil || state.Value != loc.Query().Get("state") || loc.Query().Get("nonce") == "" ||
		state.SameSite != http.SameSiteLaxMode || !state.HttpOnly || !state.Secure {
		t.Errorf("state cookie = %+v for %s", state, loc)
	}
}

// signIn walks the flow with client and returns the callback's response.
func signIn(t *testing.T, p *stubProvider, srv *httptest.Server, client *http.Client) *http.Response {
	t.Helper()
	start, err := client.Get(srv.URL + "/auth/login")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	_ = start.Body.Close()
	loc, _ := url.Parse(start.Header.Get("Location"))
	// The provider echoes back the nonce it was given, as a real one does.
	p.nonce = func() string { return loc.Query().Get("nonce") }
	resp, err := client.Get(srv.URL + "/auth/callback?code=the-code&state=" + url.QueryEscape(loc.Query().Get("state")))
	if err != nil {
		t.Fatalf("callback: %v", err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

// A browser sent to sign-in from a page link comes back to it after the provider, signed in.
func TestCallbackCompletesAndMintsASignedInSession(t *testing.T) {
	p := newStubProvider(t, "smaug")
	srv := signInServer(t, p)
	client := jarClient(t, srv)
	u, _ := url.Parse(srv.URL)
	client.Jar.SetCookies(u, []*http.Cookie{{Name: "app_next", Value: url.QueryEscape("/hosts"), Path: "/",
		Secure: true}})
	resp := signIn(t, p, srv, client)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/hosts" {
		t.Fatalf("callback = %d %q, want 303 /hosts", resp.StatusCode, resp.Header.Get("Location"))
	}
	var session *http.Cookie
	for _, c := range resp.Cookies() {
		switch c.Name {
		case "app_session":
			session = c
		case "app_oidc_state", "app_oidc_nonce", "app_oidc_pkce", "app_next":
			// Single-use: left set, a captured callback URL could be replayed.
			if c.MaxAge >= 0 {
				t.Errorf("%s was not cleared after the flow", c.Name)
			}
		}
	}
	if session == nil {
		t.Fatal("no session cookie was minted")
	}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(session)
	user, ok := httpapi.SessionUserForTest("admin-token", r)
	if !ok || user != "jan" {
		t.Errorf("session user, ok = %q, %v; want jan", user, ok)
	}
}

// The state cookie proves the flow started here; a callback whose state does not match is someone else's redirect.
func TestCallbackRejectsAForgedState(t *testing.T) {
	srv := signInServer(t, newStubProvider(t, "smaug"))
	client := jarClient(t, srv)
	start, err := client.Get(srv.URL + "/auth/login")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	_ = start.Body.Close()
	resp, err := client.Get(srv.URL + "/auth/callback?code=the-code&state=not-the-state")
	if err != nil {
		t.Fatalf("callback: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", resp.StatusCode)
	}
	for _, c := range resp.Cookies() {
		if c.Name == "app_session" && c.Value != "" {
			t.Fatal("a forged state minted a session")
		}
	}
}

// getBody fetches u and returns status and body.
func getBody(t *testing.T, client *http.Client, u string) (int, string) {
	t.Helper()
	resp, err := client.Get(u)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	return resp.StatusCode, string(raw)
}

// A provider unreachable at start leaves the pointer empty: token sign-in only, the OIDC routes absent. Once
// discovery succeeds in the background the button appears without a restart.
func TestSignInAppearsOnceTheProviderIsStored(t *testing.T) {
	p := newStubProvider(t, "smaug")
	ptr := new(atomic.Pointer[kitauth.OIDC])
	srv := httptest.NewTLSServer(httpapi.NewLoginHandler("admin-token", ptr, 0))
	t.Cleanup(srv.Close)
	client := jarClient(t, srv)

	status, body := getBody(t, client, srv.URL+"/login")
	if status != http.StatusOK || strings.Contains(body, "/auth/login") {
		t.Errorf("empty pointer: status %d, sign-in offered = %v", status, strings.Contains(body, "/auth/login"))
	}
	if !strings.Contains(body, `name="token"`) {
		t.Error("empty pointer: token form missing")
	}
	for _, path := range []string{"/auth/login", "/auth/callback?code=x&state=y"} {
		if status, _ := getBody(t, client, srv.URL+path); status != http.StatusNotFound {
			t.Errorf("empty pointer: %s status = %d, want 404", path, status)
		}
	}

	svc, err := kitauth.NewOIDC(context.Background(), kitauth.OIDCConfig{
		Issuer: p.server.URL, ClientID: "smaug", ClientSecret: "secret",
		RedirectURL: "https://smaug/auth/callback", Scopes: []string{"openid"},
		CookiePrefix: "app_", Secure: true,
	})
	if err != nil {
		t.Fatalf("NewOIDC: %v", err)
	}
	ptr.Store(svc)

	// The token form stays: it is the way back in when the provider is down.
	if _, body := getBody(t, client, srv.URL+"/login"); !strings.Contains(body, `href="/auth/login"`) ||
		!strings.Contains(body, `name="token"`) {
		t.Error("stored provider: sign-in or token form not offered")
	}
	if status, _ := getBody(t, client, srv.URL+"/auth/login"); status != http.StatusFound {
		t.Errorf("stored provider: /auth/login status = %d, want 302", status)
	}
}
