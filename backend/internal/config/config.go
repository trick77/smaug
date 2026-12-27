// Package config reads the hub's configuration from BACKEND_* environment variables.
package config

import (
	"errors"
	"fmt"
	"strings"

	"github.com/trick77/ship/kit/env"
	"github.com/trick77/toolkit/notify"
)

// MaxAdminTokenBytes bounds BACKEND_ADMIN_TOKEN. The login form caps its body at four times this, so a token this
// long still fits with every byte url-encoded as %XX. `openssl rand -hex 32`, the documented way to make one, is 64.
const MaxAdminTokenBytes = 2 << 10

// MinAdminTokenBytes is the shortest accepted BACKEND_ADMIN_TOKEN: it signs every session cookie and opens /api/v1 as
// Bearer, so a guessable one hands out every log line.
const MinAdminTokenBytes = 32

// OIDCConfig holds the OpenID Connect settings for browser sign-in. No group or role field: everyone who gets in is
// an admin; who may reach Smaug at all is the identity provider's authorization policy on this client.
type OIDCConfig struct {
	// Issuer is kept byte for byte: go-oidc compares it exactly with the discovery document, and Authentik's ends in
	// "/".
	Issuer       string
	ClientID     string
	ClientSecret string
}

// Enabled reports whether browser sign-in is configured. The issuer alone is the switch: setting it and forgetting a
// credential is a misconfiguration Load rejects, not a silent fallback to token-only sign-in.
func (c OIDCConfig) Enabled() bool { return c.Issuer != "" }

// Config holds the hub's runtime settings.
type Config struct {
	// Addr is the HTTP listen address, host:port (":8080" for every interface).
	Addr string
	// DataDir holds the hub's own state (SQLite). The log lines live in the log store.
	DataDir string
	// LogDBURL is VictoriaLogs, scheme and host without a trailing slash.
	LogDBURL string
	// PublicURL is where Smaug is reached from outside, "https://smaug.example.org" without a trailing slash.
	PublicURL string
	// AdminToken is the fallback sign-in, the Bearer token of /api/v1 and the session cookie's signing key. Required
	// even with OIDC: it is the way back in when the identity provider is down. Never log it.
	AdminToken string
	// AuthDisabled serves the UI and the API without sign-in, for local development only: refused with a PublicURL.
	AuthDisabled bool
	// OIDC is the optional browser sign-in; zero value = the admin token is the only credential.
	OIDC OIDCConfig
	// Channels take the notifications; nil = none, the feature is off.
	Channels *notify.Channels
	// ChannelsOff are the channels switched off with a leading "!", by scheme.
	ChannelsOff []string
	// ChannelList names all of them, on and off, in the variable's order.
	ChannelList []Channel
}

// Channel says of a notification channel what is safe to show.
type Channel struct {
	Type string // the URL's scheme
	// Label is the type, numbered from its second channel on ("ntfy 2"): so it says which one failed.
	Label string
	On    bool
}

// Load reads the configuration through lookup (os.Getenv in production, a map in tests) and reports every fault at
// once. Faults never quote a credential.
func Load(lookup func(string) string) (Config, error) {
	r := env.New(lookup)
	cfg := Config{
		Addr:         r.String("BACKEND_ADDR", ":8080"),
		DataDir:      r.String("BACKEND_DATA_DIR", "data"),
		LogDBURL:     baseURL(r, "BACKEND_LOGDB_URL", "http://127.0.0.1:9428"),
		PublicURL:    baseURL(r, "BACKEND_PUBLIC_URL", ""),
		AdminToken:   r.String("BACKEND_ADMIN_TOKEN", ""),
		AuthDisabled: r.Bool("BACKEND_AUTH_DISABLED", false),
		OIDC: OIDCConfig{
			Issuer:       r.String("BACKEND_OIDC_ISSUER", ""),
			ClientID:     r.String("BACKEND_OIDC_CLIENT_ID", ""),
			ClientSecret: r.String("BACKEND_OIDC_CLIENT_SECRET", ""),
		},
	}
	var err error
	if cfg.Channels, cfg.ChannelsOff, cfg.ChannelList, err = channels(r.String("BACKEND_NOTIFY_URLS", "")); err != nil {
		r.Fail("BACKEND_NOTIFY_URLS: %w", err) // names a channel by position and scheme, never its URL
	}
	public := r.String("BACKEND_PUBLIC_URL", "") != ""
	if cfg.AuthDisabled {
		if public {
			r.Fail("BACKEND_AUTH_DISABLED is for local development, refused with BACKEND_PUBLIC_URL set")
		}
		// Neither credential is read: sign-in is off, and an .env filled in for production must not half apply.
		cfg.AdminToken, cfg.OIDC = "", OIDCConfig{}
		return cfg, r.Err()
	}
	switch n := len(cfg.AdminToken); {
	case n == 0:
		r.Fail("BACKEND_ADMIN_TOKEN is required")
	case n < MinAdminTokenBytes:
		r.Fail("BACKEND_ADMIN_TOKEN must be at least %d bytes", MinAdminTokenBytes)
	case n > MaxAdminTokenBytes:
		// Longer would start a hub whose login form answers every attempt 413.
		r.Fail("BACKEND_ADMIN_TOKEN is longer than %d bytes", MaxAdminTokenBytes)
	}
	if cfg.OIDC.Enabled() {
		if cfg.OIDC.ClientID == "" {
			r.Fail("BACKEND_OIDC_CLIENT_ID is required when BACKEND_OIDC_ISSUER is set")
		}
		if cfg.OIDC.ClientSecret == "" {
			r.Fail("BACKEND_OIDC_CLIENT_SECRET is required when BACKEND_OIDC_ISSUER is set")
		}
		// Only when unset: a malformed value is baseURL's fault already and is reported once.
		if !public {
			r.Fail("BACKEND_PUBLIC_URL is required when BACKEND_OIDC_ISSUER is set (the OIDC redirect URI is derived from it)")
		}
	}
	return cfg, r.Err()
}

// RedirectURL is the OIDC redirect URI, derived from PublicURL. It must match the redirect URI registered for this
// client at the provider exactly.
func (c Config) RedirectURL() string { return c.PublicURL + "/auth/callback" }

// channels builds the channels of BACKEND_NOTIFY_URLS, nil when none is on, and lists the schemes of those switched off
// with a leading "!"; all has both. The URLs are separated by white space, one may hold a comma. A lone "!"
// ("! smtp://…") is refused: it would leave the channel on that was meant to be off.
func channels(s string) (on *notify.Channels, off []string, all []Channel, err error) {
	var urls []string
	seen := map[string]int{}
	for _, u := range strings.Fields(s) {
		rest, isOff := strings.CutPrefix(u, "!")
		c := Channel{Type: notify.Scheme(rest), On: !isOff}
		switch {
		case !isOff:
			urls = append(urls, u)
		case rest == "":
			return nil, nil, nil, errors.New(`a lone "!": write it right before the URL, as in !smtp://…`)
		default:
			off = append(off, c.Type)
		}
		c.Label = c.Type
		if seen[c.Type]++; seen[c.Type] > 1 {
			c.Label = fmt.Sprintf("%s %d", c.Type, seen[c.Type])
		}
		all = append(all, c)
	}
	if len(urls) == 0 {
		return nil, off, all, nil
	}
	on, err = notify.NewChannels(urls)
	return on, off, all, err
}

// baseURL reads an absolute http(s) URL without a path, query or fragment; a trailing slash is dropped.
func baseURL(r *env.Reader, name, def string) string {
	u := r.URL(name, def)
	if u == nil {
		return ""
	}
	if strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		r.Fail("%s: %q must be scheme and host only, without a path", name, u.Redacted())
		return ""
	}
	u.Path, u.RawPath, u.ForceQuery = "", "", false
	return u.String()
}
