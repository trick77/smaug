// Package config reads the agent's configuration from AGENT_* environment variables.
package config

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/trick77/ship/kit/env"
)

// Defaults.
const (
	DefaultSocket = "/var/run/docker.sock"
	// DefaultHostnameFile is the host's /etc/hostname as mounted into the agent container: inside it, os.Hostname()
	// is the container id.
	DefaultHostnameFile = "/host/etc/hostname"
	// TokenPrefix starts every agent token; the hub's enroll.Prefix, which the agent must not import.
	TokenPrefix = "agt_"
)

// Config holds the agent's runtime settings.
type Config struct {
	// HubURL is the Smaug hub, scheme and host without a trailing slash.
	HubURL string
	// Token authenticates the agent at the hub. A credential: never log it.
	Token string
	// Sockets are the Docker-compatible API sockets to read from.
	Sockets []string
	// HostnameFile holds the host's name; a missing or empty file falls back to os.Hostname().
	HostnameFile string
}

// Load reads the configuration through lookup (os.Getenv in production, a map in tests) and reports every fault at
// once. DOCKER_HOST is deliberately not read: the sockets are AGENT_SOCKETS alone.
func Load(lookup func(string) string) (Config, error) {
	r := env.New(lookup)
	cfg := Config{
		HubURL:       hubURL(r, "AGENT_HUB_URL"),
		Token:        token(r, "AGENT_TOKEN"),
		Sockets:      sockets(r, "AGENT_SOCKETS"),
		HostnameFile: r.String("AGENT_HOSTNAME_FILE", DefaultHostnameFile),
	}
	return cfg, r.Err()
}

// hubURL reads the required hub URL: http(s), a host, no path beyond "/", no query; a trailing slash is dropped.
func hubURL(r *env.Reader, name string) string {
	if r.String(name, "") == "" {
		r.Fail("%s is required", name)
		return ""
	}
	u := r.URL(name, "")
	if u == nil {
		return ""
	}
	if strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.User != nil {
		r.Fail("%s: %q must be scheme and host only, without a path", name, u.Redacted())
		return ""
	}
	u.Path, u.RawPath = "", ""
	return u.String()
}

// token reads the required agent token; the value never appears in a fault.
func token(r *env.Reader, name string) string {
	t := r.Required(name)
	if t != "" && !strings.HasPrefix(t, TokenPrefix) {
		r.Fail("%s: must start with %s", name, TokenPrefix)
		return ""
	}
	return t
}

// sockets reads the comma list of absolute unix socket paths, without duplicates.
func sockets(r *env.Reader, name string) []string {
	list := r.List(name, []string{DefaultSocket})
	if len(list) == 0 {
		r.Fail("%s: no socket given", name)
	}
	for i, s := range list {
		if !filepath.IsAbs(s) {
			r.Fail("%s: %q is not an absolute path", name, s)
		}
		if slices.Contains(list[:i], s) {
			r.Fail("%s: %q is listed twice", name, s)
		}
	}
	return list
}
