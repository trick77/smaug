// Command smaug is the hub: the JSON API, the agents' endpoint and the embedded UI.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	kitauth "github.com/trick77/ship/kit/auth"
	"github.com/trick77/ship/kit/httpx"
	"github.com/trick77/ship/kit/logging"
	"github.com/trick77/ship/kit/run"
	"github.com/trick77/ship/kit/version"

	"github.com/trick77/smaug/internal/alert"
	"github.com/trick77/smaug/internal/config"
	"github.com/trick77/smaug/internal/enroll"
	"github.com/trick77/smaug/internal/httpapi"
	"github.com/trick77/smaug/internal/logdb"
	"github.com/trick77/smaug/internal/meter"
	"github.com/trick77/smaug/internal/pattern"
	"github.com/trick77/smaug/internal/store"
	"github.com/trick77/smaug/web"
)

// shutdownTimeout lets in-flight requests finish on SIGTERM.
const shutdownTimeout = 5 * time.Second

func main() {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		cfg, err := config.Load(os.Getenv)
		if err != nil {
			os.Exit(1)
		}
		os.Exit(httpx.Healthcheck(httpx.LocalURL(cfg.Addr, "/healthz")))
	}
	// Run by hand: the error goes to stderr as plain text, not through the logger.
	if len(os.Args) > 1 && os.Args[1] == "host" {
		if err := hostCmd(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "smaug host: %v\n", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "notify-test" {
		if err := notifyTest(); err != nil {
			fmt.Fprintf(os.Stderr, "smaug notify-test: %v\n", err)
			os.Exit(1)
		}
		return
	}
	opts := logging.Options{Format: logging.ECS, Service: "smaug", LevelVar: "BACKEND_LOG_LEVEL"}
	// At the default level first, so the line about a bad level is ECS too.
	_, _ = logging.Setup(opts)
	// A bad BACKEND_LOG_LEVEL fails boot instead of logging at info.
	opts.Level = os.Getenv("BACKEND_LOG_LEVEL")
	log, err := logging.Setup(opts)
	if err != nil {
		slog.Error("fatal", logging.Err(err))
		os.Exit(1)
	}
	if err := serve(log); err != nil {
		log.Error("fatal", logging.Err(err))
		os.Exit(1)
	}
	log.Info("stopped")
}

// openStore opens the hub's own database in the data directory.
func openStore(ctx context.Context, cfg config.Config) (*store.Store, error) {
	return store.Open(ctx, filepath.Join(cfg.DataDir, "app.db"))
}

// hostCmd runs one `smaug host` verb against the hub's database.
func hostCmd(args []string) error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	ctx := context.Background()
	st, err := openStore(ctx, cfg)
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	return enroll.Run(ctx, st, args, os.Stdout, time.Now())
}

// notifyTest sends a test message to every channel that is on.
func notifyTest() error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	if cfg.Channels == nil {
		return errors.New(noChannel(cfg))
	}
	if err := cfg.Channels.Send("Smaug", "Test message, sent by smaug notify-test."); err != nil {
		return err
	}
	fmt.Println("sent to", strings.Join(cfg.Channels.Labels(), ", "))
	return nil
}

// noChannel says why there are no notifications.
func noChannel(cfg config.Config) string {
	if len(cfg.ChannelsOff) > 0 {
		return "every channel in BACKEND_NOTIFY_URLS is switched off"
	}
	return "BACKEND_NOTIFY_URLS is empty"
}

// oidcDiscoveryTimeout bounds one discovery attempt: an issuer that drops packets would otherwise hang it forever.
const oidcDiscoveryTimeout = 15 * time.Second

// Retry backoff after a failed discovery, doubling from the first to the last.
const (
	oidcRetryFirst = 30 * time.Second
	oidcRetryMax   = 5 * time.Minute
)

// discoverOIDC runs one discovery against the provider.
func discoverOIDC(ctx context.Context, cfg config.Config) (*kitauth.OIDC, error) {
	discovery, cancel := context.WithTimeout(ctx, oidcDiscoveryTimeout)
	defer cancel()
	return kitauth.NewOIDC(discovery, kitauth.OIDCConfig{
		Issuer:       cfg.OIDC.Issuer,
		ClientID:     cfg.OIDC.ClientID,
		ClientSecret: cfg.OIDC.ClientSecret,
		RedirectURL:  cfg.RedirectURL(),
		// No "groups": everyone who gets in is an admin, the claim would be requested and ignored.
		Scopes:       []string{"openid", "profile", "email"},
		CookiePrefix: "app_",
		Secure:       true,
	})
}

// browserSignIn sets up the OIDC sign-in; the pointer stays empty when no issuer is configured. A provider down at
// start must not take Smaug down with it: the admin token signs in while discovery retries in the background, and the
// Sign-in button appears once it succeeds. The retries stop with ctx; wg waits for them.
func browserSignIn(ctx context.Context, cfg config.Config, log *slog.Logger, wg *sync.WaitGroup) *atomic.Pointer[kitauth.OIDC] {
	log = log.With("area", "login")
	svc := new(atomic.Pointer[kitauth.OIDC])
	if cfg.AuthDisabled {
		log.Warn("sign-in is off (BACKEND_AUTH_DISABLED): everyone who reaches this address is admin")
		return svc
	}
	if !cfg.OIDC.Enabled() {
		log.Info("browser sign-in with the admin token only")
		return svc
	}
	ready := func(s *kitauth.OIDC) {
		svc.Store(s)
		log.Info("browser sign-in with OIDC", "issuer", cfg.OIDC.Issuer, "redirect", cfg.RedirectURL())
	}
	s, err := discoverOIDC(ctx, cfg)
	if err == nil {
		ready(s)
		return svc
	}
	log.Warn("OIDC discovery failed, admin token only until it succeeds", "issuer", cfg.OIDC.Issuer,
		logging.Err(err))
	wg.Go(func() {
		for delay := oidcRetryFirst; run.Sleep(ctx, delay); {
			s, err := discoverOIDC(ctx, cfg)
			if err == nil {
				ready(s)
				return
			}
			if ctx.Err() != nil {
				return
			}
			delay = min(delay*2, oidcRetryMax)
			log.Warn("OIDC discovery failed again", "issuer", cfg.OIDC.Issuer, "retry_in", delay,
				logging.Err(err))
		}
	})
	return svc
}

// Log cursors that have not moved for cursorTTL belong to containers long gone; every pruneInterval they are deleted.
const (
	cursorTTL     = 30 * 24 * time.Hour
	pruneInterval = 24 * time.Hour
)

// pruneCursors deletes old log cursors now and every pruneInterval until ctx ends.
func pruneCursors(ctx context.Context, st *store.Store, log *slog.Logger) {
	for {
		n, err := st.PruneCursors(ctx, time.Now().Add(-cursorTTL))
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			log.Warn("prune log cursors", logging.Err(err))
		default:
			log.Debug("pruned log cursors", "count", n)
		}
		if !run.Sleep(ctx, pruneInterval) {
			return
		}
	}
}

// sampleTTL is how long the hub's measurements are kept, longer than any page shows.
const sampleTTL = 90 * 24 * time.Hour

// pruneSamples deletes old measurements now and every pruneInterval until ctx ends.
func pruneSamples(ctx context.Context, st *store.Store, log *slog.Logger) {
	for {
		n, err := st.PruneStatSamples(ctx, time.Now().Add(-sampleTTL))
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			log.Warn("prune measurements", logging.Err(err))
		default:
			log.Debug("pruned measurements", "count", n)
		}
		if !run.Sleep(ctx, pruneInterval) {
			return
		}
	}
}

// notifications is the channels as the settings page shows and tests them, nil without any.
func notifications(cfg config.Config) *httpapi.Notifications {
	if len(cfg.ChannelList) == 0 {
		return nil
	}
	n := &httpapi.Notifications{Send: cfg.Channels.DeliverMessage}
	for _, c := range cfg.ChannelList {
		n.Channels = append(n.Channels, httpapi.Channel(c))
	}
	return n
}

const (
	// patternPruneDelay is when patterns are pruned first: to the registry every one counts as just used at start, an
	// earlier run would delete nothing.
	patternPruneDelay = 2 * time.Hour
	// patternPruneTimeout bounds the scan of the whole log store a run needs. The store ends it earlier unless its
	// -search.maxQueryDuration (default 30 s) allows as much.
	patternPruneTimeout = 2 * time.Minute
	// patternPruneMargin is added to the retention when patterns are pruned by their last line: the store takes lines up
	// to 2 days ahead, and a crash loses up to a day of what the registry knows.
	patternPruneMargin = 3 * 24 * time.Hour
	// patternFlushInterval is how often the patterns' last lines are written.
	patternFlushInterval = time.Minute
)

// flushPatterns writes the patterns' last lines every patternFlushInterval, and a last time when ctx ends.
func flushPatterns(ctx context.Context, patterns *pattern.Registry, log *slog.Logger) {
	flush := func() {
		if err := patterns.Flush(context.WithoutCancel(ctx)); err != nil {
			log.Warn("save the patterns' last lines", logging.Err(err))
		}
	}
	for run.Sleep(ctx, patternFlushInterval) {
		flush()
	}
	flush()
}

// prunePatterns deletes the patterns whose lines are gone, first after patternPruneDelay, then every pruneInterval
// until ctx ends. When the log store cannot say which these are, the patterns' own last lines and the retention do.
func prunePatterns(ctx context.Context, patterns *pattern.Registry, logs *logdb.Client, storeInfo *httpapi.StoreInfoCache,
	log *slog.Logger,
) {
	alive := func(ctx context.Context) ([]string, error) {
		ctx, cancel := context.WithTimeout(ctx, patternPruneTimeout)
		defer cancel()
		// All time: logdb cuts the range to what the log store takes.
		counts, err := logs.PatternCounts(ctx, logdb.Filter{End: time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)})
		ids := make([]string, len(counts))
		for i, c := range counts {
			ids[i] = c.ID
		}
		return ids, err
	}
	for delay := patternPruneDelay; run.Sleep(ctx, delay); delay = pruneInterval {
		n, err := patterns.Prune(ctx, alive)
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			log.Warn("prune patterns", logging.Err(err))
			info, _, _ := storeInfo.Get()
			if info.Retention <= 0 {
				continue // not known
			}
			n, err := patterns.PruneBefore(ctx, time.Now().Add(-info.Retention-patternPruneMargin))
			switch {
			case ctx.Err() != nil:
				return
			case err != nil:
				log.Warn("prune patterns by their last line", logging.Err(err))
			default:
				log.Debug("pruned patterns by their last line", "count", n)
			}
		default:
			log.Debug("pruned patterns", "count", n)
		}
	}
}

func serve(log *slog.Logger) error {
	started := time.Now()
	log.Info("starting", "version", version.String())
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	ctx, stop := run.Context(context.Background())
	defer stop()
	st, err := openStore(ctx, cfg)
	if err != nil {
		return err
	}
	defer func() {
		if err := st.Close(); err != nil {
			log.Error("close store", logging.Err(err))
		}
	}()
	patterns, err := pattern.NewRegistry(ctx, st, time.Now)
	if err != nil {
		return err
	}
	// Not fatal: the hub serves its pages without the log store, /readyz says it is not ready.
	logs := logdb.New(cfg.LogDBURL)
	log.Info("log store", "url", cfg.LogDBURL)

	storeInfo := httpapi.NewStoreInfoCache(logs.StoreInfo, time.Now)
	counts := meter.New(meter.Options{Store: st, StoreBytes: storeInfo.Refresh, Log: log})
	// The meter and the registry save a last time after all that counts has stopped, the requests and the background work,
	// and before the database closes: hence a context of their own, and this place among the defers.
	savingCtx, stopSaving := context.WithCancel(context.WithoutCancel(ctx))
	var saving sync.WaitGroup
	defer func() {
		stopSaving()
		saving.Wait()
	}()
	saving.Go(func() { counts.Run(savingCtx) })
	saving.Go(func() { flushPatterns(savingCtx, patterns, log) })

	var background sync.WaitGroup
	defer func() {
		stop()
		background.Wait()
	}()
	background.Go(func() { storeInfo.Refresh(ctx) }) // the meter's first reading is up to an interval away
	background.Go(func() { pruneCursors(ctx, st, log) })
	background.Go(func() { pruneSamples(ctx, st, log) })
	background.Go(func() { prunePatterns(ctx, patterns, logs, storeInfo, log) })
	var silentPatterns func(time.Time) bool
	var helloFailed func()
	if cfg.Channels != nil {
		notifier, err := alert.New(ctx, st, logs.PatternCounts, cfg.Channels, cfg.PublicURL, log)
		if err != nil {
			return err
		}
		notifier.Notified = counts.Notified
		silentPatterns, helloFailed = notifier.SilentPatterns, notifier.HelloFailed
		log.Info("notifications", "channels", cfg.Channels.Labels(), "off", cfg.ChannelsOff)
		background.Go(func() { notifier.Run(ctx) })
	} else {
		log.Info("no notifications: " + noChannel(cfg))
	}
	// A public URL means Traefik in front, one proxy.
	hops := 0
	if cfg.PublicURL != "" {
		hops = 1
	}
	srv := httpx.NewServer(cfg.Addr, httpapi.New(httpapi.Deps{Log: log, Dist: web.Dist(), Store: st,
		PingLogDB: logs.Ping, InsertLogs: logs.Insert, QueryLogs: logs.Query, LogStreamValues: logs.StreamValues,
		LogFieldValues: logs.FieldValues, Patterns: patterns, SilentPatterns: silentPatterns, HelloFailed: helloFailed,
		PatternCounts: logs.PatternCounts, PatternHits: logs.PatternHits, PatternLatest: logs.PatternLatest, LogHistogram: logs.Histogram, LogAppStats: logs.AppStats,
		LogHasLines: logs.HasLines, LogAppTotals: logs.AppTotals, LogHostTotals: logs.HostTotals, Meter: counts,
		StoreInfo: storeInfo, Started: started, Notify: notifications(cfg), AdminToken: cfg.AdminToken,
		AuthDisabled: cfg.AuthDisabled, TrustedHops: hops, OIDC: browserSignIn(ctx, cfg, log, &background), Stopping: ctx.Done()}))
	err = httpx.ServeReady(ctx, srv, shutdownTimeout, func(net.Addr) {
		log.Info("started", "addr", cfg.Addr)
	})
	// Requests outlasted shutdownTimeout, a long log query does. The server has closed their connections: a normal stop.
	if errors.Is(err, context.DeadlineExceeded) {
		log.Info("stopping, requests cut off")
		return nil
	}
	return err
}
