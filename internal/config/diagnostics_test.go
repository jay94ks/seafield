// SPDX-License-Identifier: Apache-2.0

package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/logsub"
)

func loadNodeText(t *testing.T, extra string) (Node, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "node.yaml")
	text := "version: 1\nid: node-a\ndata: " + filepath.Join(filepath.Dir(path), "state") + "\nlisten: 127.0.0.1:7443\n" + extra
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return LoadNode(path)
}

func TestDiagnosticsBlock(t *testing.T) {
	c, err := loadNodeText(t, "diagnostics: {enabled: true, debug: [network, sfcp], size: 4MiB, last: true}\n")
	if err != nil {
		t.Fatal(err)
	}
	if subs := c.Diagnostics.DebugSubs(); len(subs) != 2 || subs[0] != logsub.Network {
		t.Fatalf("debug = %v", subs)
	}
	if n, err := c.Diagnostics.SizeBytes(); err != nil || n != 4<<20 || !c.Diagnostics.Last {
		t.Fatalf("size = %d, %v", n, err)
	}
	c, err = loadNodeText(t, "")
	if err != nil || c.Diagnostics.Enabled || len(c.Diagnostics.DebugSubs()) != 0 {
		t.Fatalf("no block = %+v, %v", c.Diagnostics, err)
	}
	if n, _ := c.Diagnostics.SizeBytes(); n != logsub.DefaultRingBytes {
		t.Fatalf("default size = %d", n)
	}
	if c, err = loadNodeText(t, "diagnostics: {enabled: true, debug: [all]}\n"); err != nil || len(c.Diagnostics.DebugSubs()) != len(logsub.Names) {
		t.Fatalf("all = %v, %v", c.Diagnostics.DebugSubs(), err)
	}
}

func TestDiagnosticsBlockRefusals(t *testing.T) {
	for _, text := range []string{
		"diagnostics: {debug: [network]}\n",
		"diagnostics: {enabled: false, size: 8MiB}\n",
		"diagnostics: {last: true}\n",
		"diagnostics: {enabled: true, debug: [kernel]}\n",
		"diagnostics: {enabled: true, size: 512KiB}\n",
		"diagnostics: {enabled: true, size: 65MiB}\n",
		"diagnostics: {enabled: true, size: 8m}\n",
		"diagnostics: {enabled: true, readers: [jay]}\n",
	} {
		if _, err := loadNodeText(t, text); err == nil || !strings.Contains(err.Error(), "diagnostics") && !strings.Contains(err.Error(), "readers") {
			t.Fatalf("%q accepted: %v", text, err)
		}
	}
}
