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
	// A bad AGENT_LOG_LEVEL fails boot instead of logging at info.
	log, err := logging.Setup(logging.Options{Level: os.Getenv("AGENT_LOG_LEVEL"), LevelVar: "AGENT_LOG_LEVEL"})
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
	log.Info("starting smaug-agent", "version", version.String(), "hub", cfg.HubURL, "sockets", cfg.Sockets)
	hub := client.New(cfg.HubURL, cfg.Token, version.String(), nil)
	agent.Run(ctx, hub.Post, func(ctx context.Context) agentwire.Hello {
		return agent.Collect(ctx, cfg, runtimes, version.String())
	}, log)
}
