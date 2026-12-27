// SPDX-License-Identifier: Apache-2.0

// sfwd serves the Seafield Cluster web UI and its /api/v1 API as a host
// daemon. It talks to sfcd through the socket sfcd opens for it and holds no
// management power of its own: every cluster call runs on the logged-in
// user's session. sfcd writes its settings (SFC_WEB_*) to envFile.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/jay94ks/seafield/internal/web/daemon"
	"github.com/jay94ks/seafield/internal/web/server"
)

const (
	envFile       = "/run/sfc/web/sfwd.env"
	dataDir       = "/var/lib/sfwd"
	controlSocket = "/run/sfwd/control.sock"
)

const usage = `usage:
  sfwd [flags]                     run the web daemon
  sfwd backup create --out FILE    write web.db to FILE, sealed with this server's web seal key
  sfwd backup restore FILE         stage FILE; the daemon takes it on its next start
`

func main() {
	if len(os.Args) > 1 && os.Args[1] == "backup" {
		os.Exit(backup(os.Args[2:], os.Stderr, os.Getenv, envFile))
	}
	level := slog.LevelInfo
	if os.Getenv("SFC_WEB_LOG") == "debug" {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	cfg, err := server.ParseConfig(os.Args[1:], os.Getenv)
	if err == nil {
		err = daemon.Run(cfg, daemon.Options{ControlSocket: controlSocket, LeaseSocket: os.Getenv("SFC_WEB_DAEMON_SOCKET")}, log)
	}
	if err != nil {
		log.Error("sfwd", "err", err)
		os.Exit(1)
	}
}

// backup runs the backup commands without a running daemon's environment:
// what the environment does not say comes from the settings file.
func backup(args []string, stderr io.Writer, getenv func(string) string, settings string) int {
	fail := func(err error) int {
		fmt.Fprintln(stderr, "sfwd:", err)
		return 1
	}
	wrong := func() int {
		fmt.Fprint(stderr, usage)
		return 2
	}
	if len(args) == 0 || (args[0] != "create" && args[0] != "restore") {
		return wrong()
	}
	file, err := readEnvFile(settings)
	if err != nil {
		return fail(err)
	}
	value := func(name, fallback string) string {
		if v := getenv(name); v != "" {
			return v
		}
		if v := file[name]; v != "" {
			return v
		}
		return fallback
	}
	flags := flag.NewFlagSet("sfwd backup "+args[0], flag.ContinueOnError)
	flags.SetOutput(stderr)
	var f daemon.Files
	flags.StringVar(&f.DataDir, "data-dir", value("SFC_WEB_DATA_DIR", dataDir), "directory of web.db")
	flags.StringVar(&f.SealKeyFile, "seal-key-file", value("SFC_WEB_SEAL_KEY_FILE", ""), "file holding the web seal key")
	flags.StringVar(&f.ControlSocket, "control-socket", controlSocket, "a running daemon's control socket")
	out := ""
	if args[0] == "create" {
		flags.StringVar(&out, "out", "", "file to write")
	}
	if err := flags.Parse(args[1:]); err != nil {
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if args[0] == "create" {
		if out == "" || flags.NArg() != 0 {
			return wrong()
		}
		if err := daemon.CreateBackup(ctx, f, out); err != nil {
			return fail(err)
		}
		return 0
	}
	if flags.NArg() != 1 {
		return wrong()
	}
	if err := daemon.RestoreBackup(f, flags.Arg(0)); err != nil {
		return fail(err)
	}
	fmt.Fprintln(stderr, "sfwd: staged; restart sfwd to use it")
	return 0
}

// readEnvFile reads NAME=VALUE lines; a file that is not there is empty.
func readEnvFile(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := map[string]string{}
	s := bufio.NewScanner(f)
	for s.Scan() {
		if name, v, ok := strings.Cut(strings.TrimSpace(s.Text()), "="); ok && !strings.HasPrefix(name, "#") {
			out[name] = v
		}
	}
	return out, s.Err()
}
