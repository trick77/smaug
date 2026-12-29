package sim

import (
	"log/slog"

	"github.com/trick77/smaug/internal/agentwire"
	"github.com/trick77/smaug/internal/store"
)

// host is one machine of the cast.
type host struct {
	name         string
	intermittent bool
	sources      []source
}

// source is what an agent follows: a container or, with the runtime journal, a unit. One with a service writes ECS
// lines, any other's messages are whole lines.
type source struct {
	name, image, service string
	journal              bool
	messages             []message
}

// message is one kind of line. Its text and labels hold variables, see expand.
//
// Begins, ends and decided are parts of the simulated time, 0 its start and 1 its end, so that a short run has the same
// story as a long one. What the owner decided on, or is to decide on, begins after the first 24 hours: until then a
// host's problems are known by themselves.
type message struct {
	level  slog.Level
	text   string
	labels []string // key=value
	perDay float64
	begins float64
	ends   float64 // 0 = goes on
	recent int     // begins this many minutes before the end instead
	state  store.PatternState
	// decided is when the owner chose state.
	decided float64
	// varies is the word similar messages differ in. The owner merges them when they decide.
	varies string
}

const (
	debug = slog.LevelDebug
	info  = slog.LevelInfo
	warn  = slog.LevelWarn
	fault = slog.LevelError
)

// cast is who logs what. A container without a service has the level in its lines' text, not in message.level. The names are invented, the addresses from the ranges set aside for documentation.
var cast = []host{
	{name: "atlas", sources: []source{
		{name: "gateway", image: "nginx:1.31", messages: []message{
			{perDay: 9000, text: `{ip} - - [{clf}] "GET /products/{n} HTTP/2.0" 200 {n} "-" "Mozilla/5.0"`},
			{perDay: 3200, text: `{ip} - - [{clf}] "POST /api/cart HTTP/2.0" 201 {n} "-" "Mozilla/5.0"`},
			{perDay: 700, text: `{ip} - - [{clf}] "GET /wp-login.php HTTP/1.1" 404 153 "-" "curl/8.16"`},
			{perDay: 30, text: `{err} [error] 31#31: *{n} connect() failed (111: Connection refused) while connecting to upstream, client: {ip}, server: shop.example.org`,
				begins: 0.36, state: store.StateKnown, decided: 0.45},
			{perDay: 260, recent: 170, text: `{err} [error] 31#31: *{n} upstream timed out (110: Operation timed out) while reading response header from upstream, client: {ip}, server: shop.example.org`},
			{perDay: 45, text: `{err} [warn] 31#31: *{n} a client request body is buffered to a temporary file /var/cache/nginx/{n}, client: {ip}`},
		}},
		{name: "shop-api", image: "registry.example.org/shop-api:4.12.1", service: "shop-api", messages: []message{
			{level: info, perDay: 6500, text: "request done", labels: []string{"method=GET", "path=/api/products/{n}", "status=200", "duration_ms={ms}"}},
			{level: info, perDay: 900, text: "order {id} placed", labels: []string{"items={few}", "currency=CHF"}},
			{level: debug, perDay: 2600, text: "cache miss for product {n}", labels: []string{"cache=products"}},
			{level: warn, perDay: 60, text: "slow query took {ms}ms", labels: []string{"table=orders", "rows={n}"}},
			{level: warn, perDay: 38, text: "payment provider answered 429, retrying in {few}s", labels: []string{"provider=paywell"}, begins: 0.5, state: store.StateKnown, decided: 0.55},
			{level: fault, perDay: 3400, text: "database connection lost: broken pipe", labels: []string{"pool=primary"}, begins: 0.62, ends: 0.64, state: store.StateDone, decided: 0.66},
			{level: fault, perDay: 130, recent: 200, text: "checkout failed: payment {id} was captured twice", labels: []string{"provider=paywell", "amount={n}"}},
			{level: warn, perDay: 90, recent: 320, text: "stock of product {n} is below zero", labels: []string{"warehouse=east"}},
		}},
		{name: "docker.service", journal: true, messages: []message{
			{level: warn, perDay: 7, text: `time="{rfc}" level=warning msg="Health check for container {hex} error: timed out"`},
			{level: fault, perDay: 3, text: `time="{rfc}" level=error msg="restartmanager wait error: container {hex} is marked for removal"`, begins: 0.4, state: store.StateIgnored, decided: 0.42},
		}},
	}},
	{name: "boreas", sources: []source{
		{name: "postgres", image: "postgres:18", messages: []message{
			{perDay: 280, text: "{pg} UTC [{few}] LOG:  checkpoint complete: wrote {n} buffers"},
			{perDay: 25, text: `{pg} UTC [{n}] ERROR:  duplicate key value violates unique constraint "cart_pkey"`, begins: 0.37, state: store.StateKnown, decided: 0.4},
			{perDay: 48, recent: 95, text: "{pg} UTC [{n}] ERROR:  canceling statement due to lock timeout"},
			{perDay: 500, text: "{pg} UTC [{n}] FATAL:  sorry, too many clients already", begins: 0.62, ends: 0.64, state: store.StateDone, decided: 0.66},
		}},
		{name: "shipping", image: "registry.example.org/shipping:2.8.0", service: "shipping", messages: []message{
			{level: info, perDay: 1300, text: "label printed for order {id}", labels: []string{"format=pdf"}},
			{level: info, perDay: 2100, text: "tracking updated", labels: []string{"parcels={few}", "duration_ms={ms}"}},
			{level: fault, perDay: 24, text: "carrier northpost refused the label: status 503", labels: []string{"order={id}"}, begins: 0.38, varies: "northpost", state: store.StateKnown, decided: 0.5},
			{level: fault, perDay: 17, text: "carrier swiftbox refused the label: status 503", labels: []string{"order={id}"}, begins: 0.41, varies: "swiftbox"},
			{level: fault, perDay: 11, text: "carrier parcelino refused the label: status 503", labels: []string{"order={id}"}, begins: 0.44, varies: "parcelino"},
			{level: warn, perDay: 14, text: "address of order {id} could not be verified", begins: 0.7, state: store.StateKnown, decided: 0.72},
		}},
		{name: "mailer", image: "registry.example.org/mailer:1.9.3", service: "mailer", messages: []message{
			{level: info, perDay: 1500, text: "message {id} delivered", labels: []string{"template=order-confirmation", "duration_ms={ms}"}},
			{level: debug, perDay: 1500, text: "smtp session opened", labels: []string{"relay=smtp.example.org"}},
			{level: warn, perDay: 33, text: "message {id} deferred: greylisted", labels: []string{"attempt={few}"}},
			// Called done, and back again.
			{level: fault, perDay: 150, text: "smtp relay rejected the login", labels: []string{"relay=smtp.example.org"}, begins: 0.45, ends: 0.48, state: store.StateDone, decided: 0.5},
			{level: fault, perDay: 70, recent: 260, text: "smtp relay rejected the login", labels: []string{"relay=smtp.example.org"}},
		}},
		{name: "kernel", journal: true, messages: []message{
			{level: warn, perDay: 4, text: "TCP: request_sock_TCP: Possible SYN flooding on port 443. Sending cookies."},
		}},
	}},
	{name: "cygnus", sources: []source{
		{name: "photos", image: "registry.example.org/photos:0.31.0", service: "photos", messages: []message{
			{level: info, perDay: 1900, text: "thumbnail created", labels: []string{"album={n}", "duration_ms={ms}"}},
			{level: info, perDay: 240, text: "album {n} shared", begins: 0.15},
			{level: debug, perDay: 1200, text: "exif read from {few} files", begins: 0.08},
			{level: warn, perDay: 29, text: "no gps position in upload {id}"},
			{level: fault, perDay: 85, recent: 45, text: "could not decode image {id}: unsupported color profile", labels: []string{"album={n}"}},
		}},
		{name: "search", image: "registry.example.org/search:3.2.0", service: "search", messages: []message{
			{level: info, perDay: 2700, text: "query answered", labels: []string{"hits={n}", "duration_ms={ms}"}},
			{level: info, perDay: 48, text: "index merged {few} segments", begins: 0.25},
			{level: warn, perDay: 21, text: "index is {few} minutes behind", begins: 0.55, state: store.StateIgnored, decided: 0.58},
			{level: fault, perDay: 9, text: "shard {few} did not answer in time", begins: 0.8, state: store.StateKnown, decided: 0.83},
		}},
		{name: "redis", image: "redis:8", messages: []message{
			{perDay: 190, text: "1:M {redis} * Background saving terminated with success"},
			{perDay: 60, text: "1:M {redis} * DB saved on disk", begins: 0.2},
		}},
		{name: "sudo", journal: true, messages: []message{
			{level: warn, perDay: 1.5, text: "pam_unix(sudo:auth): conversation failed"},
		}},
	}},
	{name: "attic", intermittent: true, sources: []source{
		{name: "backup", image: "registry.example.org/backup:1.4.2", service: "backup", messages: []message{
			{level: info, perDay: 420, text: "snapshot of volume {few} saved", labels: []string{"bytes={n}", "duration_ms={ms}"}},
			{level: info, perDay: 24, text: "old snapshots removed", labels: []string{"count={few}"}, begins: 0.3},
			{level: warn, perDay: 16, text: "volume {few} is {pct} full", begins: 0.6, state: store.StateKnown, decided: 0.65},
			{level: fault, perDay: 30, recent: 130, text: "snapshot of volume {few} is incomplete: checksum mismatch", labels: []string{"repository=offsite"}},
		}},
	}},
}

func (s source) runtime() string {
	if s.journal {
		return agentwire.RuntimeJournal
	}
	return "docker"
}
