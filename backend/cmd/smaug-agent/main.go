// Command smaug-agent tells the Smaug hub which containers run on this host.
package main

import (
	"context"
	"log/slog"
	"os"

	"github.com/trick77/ship/kit/logging"
	"github.com/trick77/ship/kit/run"
	"github.com/trick77/ship/kit/version"

	"github.com/trick77/smaug/internal/agent"
	"github.com/trick77/smaug/internal/agent/client"
	"github.com/trick77/smaug/internal/agent/collect"
	"github.com/trick77/smaug/internal/agent/config"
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
	for _, s := range cfg.Sockets {
		runtimes = append(runtimes, collect.New(s))
	}
	ctx, stop := run.Context(context.Background())
	defer stop()
	log.Info("started", "version", version.String(), "url", cfg.HubURL, "sockets", cfg.Sockets)
	hub := client.New(cfg.HubURL, cfg.Token, version.String(), nil)
	agent.Run(ctx, hub.Post, func(ctx context.Context) agentwire.Hello {
		return agent.Collect(ctx, cfg, runtimes, version.String())
	}, log)
	log.Info("stopped")
}
