// Command smaug-agent tells the Smaug hub which containers run on this host and sends it their logs.
package main

import (
	"context"
	"log/slog"
	"os"
	"sync"

	"github.com/trick77/ship/kit/logging"
	"github.com/trick77/ship/kit/run"
	"github.com/trick77/ship/kit/version"

	"github.com/trick77/smaug/internal/agent"
	"github.com/trick77/smaug/internal/agent/client"
	"github.com/trick77/smaug/internal/agent/collect"
	"github.com/trick77/smaug/internal/agent/config"
	"github.com/trick77/smaug/internal/agent/ship"
	"github.com/trick77/smaug/internal/agentwire"
)

func main() {
	opts := logging.Options{Format: logging.ECS, Service: "smaug-agent", LevelVar: "AGENT_LOG_LEVEL"}
	// At the default level first, so the line about a bad level is ECS too.
	_, _ = logging.Setup(opts)
	// A bad AGENT_LOG_LEVEL fails boot instead of logging at info.
	opts.Level = os.Getenv("AGENT_LOG_LEVEL")
	log, err := logging.Setup(opts)
	if err != nil {
		slog.Error("fatal", logging.Err(err))
		os.Exit(1)
	}
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		log.Error("fatal", logging.Err(err))
		os.Exit(1)
	}
	runtimes := make([]*collect.Runtime, 0, len(cfg.Sockets))
	readers := make([]ship.Runtime, 0, len(cfg.Sockets))
	for _, s := range cfg.Sockets {
		rt := collect.New(s)
		runtimes, readers = append(runtimes, rt), append(readers, rt)
	}
	ctx, stop := run.Context(context.Background())
	defer stop()
	log.Info("started", "version", version.String(), "url", cfg.HubURL, "sockets", cfg.Sockets,
		"backfill", cfg.Backfill.String(), "buffer_bytes", cfg.Buffer, "journal", cfg.JournalDir)
	if cfg.JournalDir == "" {
		log.Info("the host's journal is not mounted, only the containers' logs are read", "default", config.DefaultJournalDir)
	}
	hub := client.New(cfg.HubURL, cfg.Token, version.String(), nil)
	shipping := ship.Options{Hub: hub, Runtimes: readers, Backfill: cfg.Backfill, Buffer: cfg.Buffer,
		BatchAge: cfg.BatchAge, Log: log}
	if cfg.JournalDir != "" {
		shipping.Journal = &ship.JournalOptions{Dir: cfg.JournalDir}
	}
	logs := ship.New(shipping)
	var hello sync.WaitGroup
	hello.Go(func() {
		agent.Run(ctx, hub.Post, func(ctx context.Context) agentwire.Hello {
			return agent.Collect(ctx, cfg, runtimes, version.String(), logs.Status, logs.Journal)
		}, log)
	})
	logs.Run(ctx)
	hello.Wait()
	log.Info("stopped")
}
