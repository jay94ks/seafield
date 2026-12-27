// SPDX-License-Identifier: Apache-2.0

// sfc-web serves the Seafield Cluster web UI and its /api/v1 API. It runs as its own
// container with sfcd's Unix socket mounted in, and talks to sfcd only
// through the internal/web/sfc client interface. It holds no management
// power of its own: every cluster call runs on the logged-in user's session.
package main

import (
	"log/slog"
	"os"

	"github.com/jay94ks/seafield/internal/web/daemon"
	"github.com/jay94ks/seafield/internal/web/server"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "provider-log" {
		os.Exit(providerLogTool(os.Args[2:], os.Stdout, os.Stderr, os.Getenv))
	}
	// SFC_WEB_LOG=debug adds the reason of every refused API request
	// (internal/web/server/refusal_log.go); the default is info.
	level := slog.LevelInfo
	if os.Getenv("SFC_WEB_LOG") == "debug" {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	if err := run(log); err != nil {
		log.Error("sfc-web", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	cfg, err := server.ParseConfig(os.Args[1:], os.Getenv)
	if err != nil {
		return err
	}
	return daemon.Run(cfg, daemon.Options{}, log)
}
