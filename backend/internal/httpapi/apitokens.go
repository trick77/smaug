package httpapi

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/trick77/ship/kit/httpx"
	"github.com/trick77/ship/kit/logging"
	kitsecret "github.com/trick77/ship/kit/secret"

	"github.com/trick77/smaug/internal/enroll"
	"github.com/trick77/smaug/internal/store"
)

const (
	// apiTokenPrefix marks an API token, so a leaked one is recognisable: the agent masks this shape (collect.redact).
	apiTokenPrefix = "api_"
	// shownPrefix is how much of an API token is kept in the clear and logged: apiTokenPrefix and 4 more.
	shownPrefix = len(apiTokenPrefix) + 4
	// maxTokenName caps an API token's name, in characters.
	maxTokenName = 64
	// maxTokenBody bounds the body that creates one.
	maxTokenBody = 4 << 10
)

// tokenLifetimes are the days an API token may be created for; 0 never expires.
var tokenLifetimes = map[int]bool{0: true, 30: true, 90: true}

// apiTokenRow is one API token as the API shows it, never with its secret.
type apiTokenRow struct {
	ID         int64      `json:"id"`
	Name       string     `json:"name"`
	Prefix     string     `json:"prefix"`
	CreatedAt  time.Time  `json:"createdAt"`
	ExpiresAt  *time.Time `json:"expiresAt"`  // null never expires
	LastUsedAt *time.Time `json:"lastUsedAt"` // null: never used
}

func toAPITokenRow(t store.APIToken) apiTokenRow {
	return apiTokenRow{ID: t.ID, Name: t.Name, Prefix: t.Prefix, CreatedAt: t.CreatedAt, ExpiresAt: t.ExpiresAt,
		LastUsedAt: t.LastUsedAt}
}

func (a *api) getAPITokens(w http.ResponseWriter, r *http.Request) {
	tokens, err := a.d.Store.APITokens(r.Context())
	if err != nil {
		failed(w, r, err)
		return
	}
	rows := make([]apiTokenRow, 0, len(tokens))
	for _, t := range tokens {
		rows = append(rows, toAPITokenRow(t))
	}
	httpx.WriteJSON(w, http.StatusOK, map[string][]apiTokenRow{"tokens": rows})
}

// postAPIToken creates an API token. Its secret is in this answer only.
func (a *api) postAPIToken(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name          string `json:"name"`
		ExpiresInDays *int   `json:"expiresInDays"` // required: a token for ever is nobody's default
	}
	if !httpx.DecodeJSONWith(w, r, &in, maxTokenBody, httpx.DecodeOptions{Strict: true}) {
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if n := utf8.RuneCountInString(in.Name); n < 1 || n > maxTokenName {
		httpx.WriteError(w, http.StatusBadRequest, "name must be 1 to 64 characters")
		return
	}
	if in.ExpiresInDays == nil || !tokenLifetimes[*in.ExpiresInDays] {
		httpx.WriteError(w, http.StatusBadRequest, "expiresInDays must be 0 (never), 30 or 90")
		return
	}
	secret, hash, err := enroll.Mint(apiTokenPrefix)
	if err != nil {
		failed(w, r, err)
		return
	}
	t := store.APIToken{Name: in.Name, TokenHash: hash, Prefix: secret[:shownPrefix], CreatedAt: a.d.Now()}
	if days := *in.ExpiresInDays; days > 0 {
		at := t.CreatedAt.Add(time.Duration(days) * 24 * time.Hour)
		t.ExpiresAt = &at
	}
	if t, err = a.d.Store.AddAPIToken(r.Context(), t); err != nil {
		failed(w, r, err)
		return
	}
	a.d.Log.InfoContext(r.Context(), "api token created", "id", t.ID, "name", t.Name, "prefix", t.Prefix)
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusCreated, struct {
		Token  apiTokenRow `json:"token"`
		Secret string      `json:"secret"`
	}{toAPITokenRow(t), secret})
}

func (a *api) deleteAPIToken(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err == nil {
		err = a.d.Store.DeleteAPIToken(r.Context(), id)
	} else {
		err = store.ErrNoAPIToken
	}
	if errors.Is(err, store.ErrNoAPIToken) {
		httpx.WriteError(w, http.StatusNotFound, "no such token")
		return
	}
	if err != nil {
		failed(w, r, err)
		return
	}
	a.d.Log.InfoContext(r.Context(), "api token revoked", "id", id)
	w.WriteHeader(http.StatusNoContent)
}

// withAPIToken serves a request that carries an API token from read, which has only the routes a token may use, and
// every other request from next, the admin gate. A request with an API token is judged by that alone, its cookie does
// not count. Any other Authorization header goes to next: a proxy in front may add its own.
func (a *api) withAPIToken(read, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secret, ok := httpx.Bearer(r)
		if !ok || !strings.HasPrefix(secret, apiTokenPrefix) || kitsecret.Match(secret, a.d.AdminToken) {
			next.ServeHTTP(w, r)
			return
		}
		t, found, err := a.d.Store.APITokenByHash(r.Context(), enroll.Hash(secret))
		if err != nil {
			failed(w, r, err)
			return
		}
		now := a.d.Now()
		reason := ""
		switch {
		case !found:
			reason = "unknown"
		case t.ExpiresAt != nil && !now.Before(*t.ExpiresAt):
			reason = "expired"
		}
		if reason != "" {
			a.refusedAPIToken(r, reason, secret)
			w.Header().Set("Cache-Control", "no-store")
			unauthorized(w)
			return
		}
		if err := a.d.Store.TouchAPIToken(r.Context(), t, now); err != nil {
			// Admitted anyway: a missed timestamp costs nothing.
			a.d.Log.WarnContext(r.Context(), "api token's use not recorded", "id", t.ID, logging.Err(err))
		}
		read.ServeHTTP(w, r)
	})
}

// forbiddenToAPIToken answers a valid API token on a route or with a method it may not use.
func (a *api) forbiddenToAPIToken(w http.ResponseWriter, r *http.Request) {
	secret, _ := httpx.Bearer(r)
	a.refusedAPIToken(r, "route not allowed", secret)
	httpx.WriteError(w, http.StatusForbidden, "not allowed with an API token")
}

func (a *api) refusedAPIToken(r *http.Request, reason, secret string) {
	a.d.Log.WarnContext(r.Context(), "api token refused", "reason", reason,
		"prefix", secret[:min(len(secret), shownPrefix)], "ip", httpx.ClientIP(r, a.d.TrustedHops))
}
