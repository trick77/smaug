package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/trick77/smaug/internal/enroll"
)

type createdToken struct {
	Token  apiTokenRow `json:"token"`
	Secret string      `json:"secret"`
}

// mint creates an API token as the admin.
func (fx *fixture) mint(t *testing.T, name string, days int) createdToken {
	t.Helper()
	rec := fx.do(http.MethodPost, "/api/v1/tokens", fmt.Sprintf(`{"name":%q,"expiresInDays":%d}`, name, days),
		"Authorization", "Bearer "+adminToken)
	if rec.Code != http.StatusCreated || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("POST tokens = %d %s", rec.Code, rec.Body)
	}
	var c createdToken
	if err := json.Unmarshal(rec.Body.Bytes(), &c); err != nil {
		t.Fatal(err)
	}
	return c
}

func (fx *fixture) code(method, path, secret string, headers ...string) int {
	return fx.do(method, path, "", append(headers, "Authorization", "Bearer "+secret)...).Code
}

func TestAPIToken_create(t *testing.T) {
	fx := newFixture(t)
	if rec := fx.adminGet("/api/v1/tokens"); rec.Body.String() != `{"tokens":[]}`+"\n" {
		t.Errorf("no tokens: %s", rec.Body)
	}
	c := fx.mint(t, "  mac ", 30)
	if !regexp.MustCompile(`^api_[A-Za-z0-9_-]{43}$`).MatchString(c.Secret) {
		t.Errorf("secret = %q", c.Secret)
	}
	if exp := fx.now.Add(30 * 24 * time.Hour); c.Token.Name != "mac" || c.Token.Prefix != c.Secret[:8] ||
		c.Token.ExpiresAt == nil || !c.Token.ExpiresAt.Equal(exp) || c.Token.LastUsedAt != nil {
		t.Errorf("token = %+v", c.Token)
	}
	if forever := fx.mint(t, "x", 0); forever.Token.ExpiresAt != nil {
		t.Errorf("a token without expiry expires at %v", forever.Token.ExpiresAt)
	}
	rec := fx.adminGet("/api/v1/tokens")
	if strings.Contains(rec.Body.String(), c.Secret) || !strings.Contains(rec.Body.String(), c.Token.Prefix) {
		t.Errorf("list = %s", rec.Body)
	}
	for _, body := range []string{"", "{}", `{"name":"x"}`, `{"name":" ","expiresInDays":30}`,
		`{"name":"x","expiresInDays":31}`, `{"name":"x","expiresInDays":30,"scope":"all"}`,
		`{"name":"` + strings.Repeat("ä", maxTokenName+1) + `","expiresInDays":30}`} {
		rec := fx.do(http.MethodPost, "/api/v1/tokens", body, "Authorization", "Bearer "+adminToken)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400", body, rec.Code)
		}
	}
	fx.mint(t, strings.Repeat("ä", maxTokenName), 90)
}

// An API token reads the logs and what they need, nothing else, whoever's cookie comes with it.
func TestAPIToken_routes(t *testing.T) {
	fx, _ := logFixture(t)
	c := fx.mint(t, "mac", 90)
	cookie := NewSessionCookieForTest(adminToken, "jan").String()
	for _, path := range []string{"/api/v1/version", "/api/v1/hosts", "/api/v1/logs", "/api/v1/logs/facets"} {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			if code := fx.code(method, path, c.Secret); code != http.StatusOK {
				t.Errorf("%s %s = %d, want 200", method, path, code)
			}
		}
		if code := fx.code(http.MethodPost, path, c.Secret); code != http.StatusForbidden {
			t.Errorf("POST %s = %d, want 403", path, code)
		}
	}
	own := fmt.Sprintf("/api/v1/tokens/%d", c.Token.ID)
	for _, r := range [][2]string{{http.MethodGet, "/api/v1/me"}, {http.MethodGet, "/api/v1/tokens"},
		{http.MethodPost, "/api/v1/tokens"}, {http.MethodDelete, own},
		{http.MethodPut, "/api/v1/hosts/web1/intermittent"}, {http.MethodGet, "/api/v1/problems/x"},
		{http.MethodGet, "/api/v1/nope"}} {
		if code := fx.code(r[0], r[1], c.Secret, "Cookie", cookie); code != http.StatusForbidden {
			t.Errorf("%s %s = %d, want 403", r[0], r[1], code)
		}
	}
	// Not the UI and not the agents' API.
	if code := fx.code(http.MethodGet, "/", c.Secret); code != http.StatusSeeOther {
		t.Errorf("GET / = %d, want the sign-in page", code)
	}
	if code := fx.code(http.MethodGet, "/api/agent/v1/cursors", c.Secret); code != http.StatusUnauthorized {
		t.Errorf("the agent API = %d, want 401", code)
	}
}

func TestAPIToken_refused(t *testing.T) {
	var log bytes.Buffer
	fx := newFixture(t, func(d *Deps) { d.Log = slog.New(slog.NewTextHandler(&log, nil)) })
	c, revoked := fx.mint(t, "mac", 30), fx.mint(t, "old", 0)
	cookie := NewSessionCookieForTest(adminToken, "jan").String()
	const path = "/api/v1/version"
	unknown := apiTokenPrefix + strings.Repeat("x", 43)
	if code := fx.code(http.MethodGet, path, unknown, "Cookie", cookie); code != http.StatusUnauthorized {
		t.Errorf("an unknown token with a cookie = %d, want 401", code)
	}
	if code := fx.code(http.MethodGet, path, apiTokenPrefix); code != http.StatusUnauthorized {
		t.Errorf("the bare prefix = %d, want 401", code)
	}
	// Another Authorization, from a proxy in front, leaves the cookie its say.
	if code := fx.code(http.MethodGet, path, "id-token", "Cookie", cookie); code != http.StatusOK {
		t.Errorf("a foreign bearer with a cookie = %d, want 200", code)
	}
	del := fmt.Sprintf("/api/v1/tokens/%d", revoked.Token.ID)
	for _, want := range []int{http.StatusNoContent, http.StatusNotFound} {
		if code := fx.code(http.MethodDelete, del, adminToken); code != want {
			t.Errorf("DELETE = %d, want %d", code, want)
		}
	}
	if code := fx.code(http.MethodDelete, "/api/v1/tokens/x", adminToken); code != http.StatusNotFound {
		t.Errorf("DELETE of no id = %d, want 404", code)
	}
	if code := fx.code(http.MethodGet, path, revoked.Secret); code != http.StatusUnauthorized {
		t.Errorf("a revoked token = %d, want 401", code)
	}
	fx.now = c.Token.ExpiresAt.Add(-time.Second)
	if code := fx.code(http.MethodGet, path, c.Secret); code != http.StatusOK {
		t.Errorf("just before its expiry = %d, want 200", code)
	}
	fx.now = *c.Token.ExpiresAt
	if code := fx.code(http.MethodGet, path, c.Secret); code != http.StatusUnauthorized {
		t.Errorf("at its expiry = %d, want 401", code)
	}
	for _, want := range []string{`reason=unknown prefix=api_xxxx ip=127.0.0.1`, `reason=expired prefix=` + c.Token.Prefix} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("the log lacks %q:\n%s", want, log.String())
		}
	}
	for _, secret := range []string{c.Secret, revoked.Secret, unknown} {
		if strings.Contains(log.String(), secret) {
			t.Errorf("a token is in the log:\n%s", log.String())
		}
	}
}

func TestAPIToken_lastUsed(t *testing.T) {
	fx := newFixture(t)
	c := fx.mint(t, "mac", 0)
	fx.now = fx.now.Add(time.Hour)
	fx.code(http.MethodGet, "/api/v1/version", c.Secret)
	got, found, err := fx.store.APITokenByHash(t.Context(), enroll.Hash(c.Secret))
	if err != nil || !found || got.LastUsedAt == nil || !got.LastUsedAt.Equal(fx.now) {
		t.Errorf("last use = %v, %v, want %v", got.LastUsedAt, err, fx.now)
	}
}

func TestAPIToken_databaseDown(t *testing.T) {
	fx := newFixture(t)
	c := fx.mint(t, "mac", 0)
	if err := fx.store.Close(); err != nil {
		t.Fatal(err)
	}
	if code := fx.code(http.MethodGet, "/api/v1/version", c.Secret); code != http.StatusInternalServerError {
		t.Errorf("a token = %d, want 500", code)
	}
	for method, path := range map[string]string{http.MethodGet: "/api/v1/tokens", http.MethodDelete: "/api/v1/tokens/1"} {
		if code := fx.code(method, path, adminToken); code != http.StatusInternalServerError {
			t.Errorf("%s = %d, want 500", method, code)
		}
	}
	rec := fx.do(http.MethodPost, "/api/v1/tokens", `{"name":"x","expiresInDays":0}`, "Authorization", "Bearer "+adminToken)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("POST = %d, want 500", rec.Code)
	}
}
