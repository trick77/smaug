// Package config reads the agent's configuration from AGENT_* environment variables.
package config

import (
	"path/filepath"
	"slices"
	"strings"
	"time"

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

	DefaultBackfill  = 24 * time.Hour
	DefaultBufferMiB = 64
	// minBufferMiB leaves room for some full batches; maxBufferMiB only keeps the bytes an int.
	minBufferMiB = 8
	maxBufferMiB = 1 << 20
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
	// Backfill is how far before the agent's start the log of a container the hub does not know yet is read.
	Backfill time.Duration
	// Buffer is how many bytes of log lines are held while the hub does not take them.
	Buffer int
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
		Backfill:     backfill(r, "AGENT_BACKFILL"),
		Buffer:       buffer(r, "AGENT_BUFFER_MIB"),
	}
	return cfg, r.Err()
}

// backfill reads a duration that may be 0: nothing from before the start.
func backfill(r *env.Reader, name string) time.Duration {
	d := r.Duration(name, DefaultBackfill)
	if d < 0 {
		r.Fail("%s: %s is negative", name, d)
	}
	return d
}

// buffer reads a size in MiB and returns bytes.
func buffer(r *env.Reader, name string) int {
	n := r.Int(name, DefaultBufferMiB)
	if n < minBufferMiB || n > maxBufferMiB {
		r.Fail("%s: %d is not between %d and %d (MiB)", name, n, minBufferMiB, maxBufferMiB)
		return 0
	}
	return n << 20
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
