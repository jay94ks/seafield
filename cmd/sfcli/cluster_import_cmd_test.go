// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/exportbundle"
)

func runImport(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := clusterImportCommand(&globals{})
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	cmd.Flags(fs)
	if err := fs.Parse(args); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := cmd.Run(&cli.Context{Ctx: context.Background(), Out: &out, Err: &out, Flags: fs}, fs.Args())
	return out.String(), err
}

func TestImportCheckPrintsTheBundleAndWritesNothing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "b")
	b := exportbundle.Bundle{ID: "b1", SnapshotIndex: 9, SnapshotAt: 100, Items: []exportbundle.Item{
		{Kind: "domains", OldID: "example.org", OldRevision: 1, Data: []byte(`{"a":1}`)},
		{Kind: "secrets", OldID: "/db", OldRevision: 2, Data: []byte(`{"n":1}`), Sealed: []byte("box")},
	}}
	if err := exportbundle.Write(dir, b); err != nil {
		t.Fatal(err)
	}
	out, err := runImport(t, "--check", dir)
	if err != nil || !strings.Contains(out, "snapshot index 9") || !strings.Contains(out, "domains    1") || !strings.Contains(out, "1 item(s) carry a sealed secret") {
		t.Fatalf("out=%q err=%v", out, err)
	}
}

func TestImportRefusesATamperedBundle(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "b")
	b := exportbundle.Bundle{ID: "b1", Items: []exportbundle.Item{{Kind: "domains", OldID: "x.org", OldRevision: 1, Data: []byte(`{"a":1}`)}}}
	if err := exportbundle.Write(dir, b); err != nil {
		t.Fatal(err)
	}
	if err := writeFileForTest(filepath.Join(dir, "domains.json"), `[{"Kind":"domains","OldID":"x.org","OldRevision":1,"Data":{"a":2}}]`); err != nil {
		t.Fatal(err)
	}
	if _, err := runImport(t, "--check", dir); err == nil {
		t.Fatal("a tampered bundle was accepted")
	}
}

func TestImportWithoutCheckIsRefused(t *testing.T) {
	if _, err := runImport(t, t.TempDir()); err == nil {
		t.Fatal("import without --check ran")
	}
}

func writeFileForTest(p, s string) error { return os.WriteFile(p, []byte(s), 0o600) }
