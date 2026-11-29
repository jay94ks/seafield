// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/logsub"
)

func writeNodeYAML(t *testing.T, path, extra string) config.Node {
	t.Helper()
	text := "version: 1\nid: node-a\ndata: " + filepath.Join(filepath.Dir(path), "state") + "\nlisten: 127.0.0.1:7443\n" + extra
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := config.LoadNode(path)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// A reload applies only diagnostics; other changes wait for a restart.
func TestReloadAppliesOnlyDiagnostics(t *testing.T) {
	defer log.SetOutput(os.Stderr)
	path := filepath.Join(t.TempDir(), "node.yaml")
	running := writeNodeYAML(t, path, "")
	var stderr bytes.Buffer
	g := openLog(running, &stderr)
	if g.Levels.Debug(logsub.Network) {
		t.Fatal("debug on without diagnostics")
	}
	writeNodeYAML(t, path, "diagnostics: {enabled: true, debug: [network], last: true}\n")
	running = reloadDiagnostics(g, path, running)
	if !g.Levels.Debug(logsub.Network) || !running.Diagnostics.Last {
		t.Fatal("reload did not apply diagnostics")
	}
	if strings.Contains(stderr.String(), "outside diagnostics") {
		t.Fatalf("false restart warning: %s", stderr.String())
	}
	writeNodeYAML(t, path, "diagnostics: {enabled: true}\ncontainers: {enabled: true}\n")
	running = reloadDiagnostics(g, path, running)
	if g.Levels.Debug(logsub.Network) || running.Modules["workload"].Enabled {
		t.Fatal("reload applied a non-diagnostics change or kept old debug")
	}
	if !strings.Contains(stderr.String(), "only after sfcd restarts") {
		t.Fatalf("no restart warning: %s", stderr.String())
	}
	g.For(logsub.Diag).Info("before exit")
	closeLog(g, running)
	if _, err := os.Stat(filepath.Join(running.Node.StateDir, "logs", logsub.LastFile)); !os.IsNotExist(err) {
		t.Fatalf("last file written with last off: %v", err)
	}
	running.Diagnostics.Last = true
	closeLog(g, running)
	if raw, err := os.ReadFile(filepath.Join(running.Node.StateDir, "logs", logsub.LastFile)); err != nil || !strings.Contains(string(raw), "before exit") {
		t.Fatalf("last file = %s, %v", raw, err)
	}
}
