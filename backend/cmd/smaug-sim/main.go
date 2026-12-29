// Command smaug-sim fills an empty hub with invented logs, while the hub is not running. scripts/demo.sh runs it. It
// prints how many lines it stored.
package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/trick77/smaug/internal/config"
	"github.com/trick77/smaug/internal/devtools/sim"
	"github.com/trick77/smaug/internal/logdb"
	"github.com/trick77/smaug/internal/store"
)

func main() {
	if err := fill(context.Background()); err != nil {
		fmt.Fprintf(os.Stderr, "smaug-sim: %v\n", err)
		os.Exit(1)
	}
}

func fill(ctx context.Context) (err error) {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	st, err := store.Open(ctx, filepath.Join(cfg.DataDir, "app.db"))
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := st.Close(); err == nil {
			err = closeErr
		}
	}()
	logs := logdb.New(cfg.LogDBURL)
	lines, err := sim.Fill(ctx, sim.Options{Store: st, Insert: logs.Insert, HasLines: logs.HasLines, Now: time.Now(),
		Span: sim.Span, Volume: 1})
	if err != nil {
		return err
	}
	fmt.Println(lines)
	return nil
}
