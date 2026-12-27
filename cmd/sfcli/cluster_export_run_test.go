// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/hex"
	"path/filepath"
	"testing"

	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/exportseal"
	"github.com/jay94ks/seafield/internal/exportsnapshot"
)

// `cluster export` against a running node: --check and --out succeed, the
// written bundle reads back, and two exports carry different bundle IDs.
func TestClusterExportAgainstANode(t *testing.T) {
	n := newCLINode(t)
	t.Setenv("SFC_NONINTERACTIVE", "1")
	n.run(0, "cluster", "exportable", "on")
	public, private, err := exportseal.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	defer private.Destroy()
	n.run(0, "cluster", "export", "--check")
	ids := map[string]bool{}
	for _, name := range []string{"first", "second"} {
		dir := filepath.Join(t.TempDir(), name)
		n.run(0, "cluster", "export", "--out", dir, "--import-key", hex.EncodeToString(public[:]), "--import-key-fingerprint", exportsnapshot.Fingerprint(public))
		bundle, _, err := exportbundle.Read(dir)
		if err != nil {
			t.Fatal("read", name, err)
		}
		if bundle.ID == "" || ids[bundle.ID] {
			t.Fatalf("%s: bundle ID %q is empty or repeated", name, bundle.ID)
		}
		ids[bundle.ID] = true
	}
}
