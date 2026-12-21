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

type fakeAdopted map[string]map[string]exportbundle.Adopted

func (f fakeAdopted) Adopted(_ context.Context, kind string) (map[string]exportbundle.Adopted, error) {
	return f[kind], nil
}
func (f fakeAdopted) Adopt(context.Context, exportbundle.Adoption) (string, error) {
	panic("a dry run must not adopt")
}

func dryBundle(t *testing.T) (exportbundle.Bundle, exportbundle.Manifest) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "b")
	b := exportbundle.Bundle{ID: "b1", Items: []exportbundle.Item{
		{Kind: "tenants", OldID: "shop", OldRevision: 1, Data: []byte(`{"ID":"shop"}`)},
		{Kind: "domains", OldID: "example.org", OldRevision: 1, Data: []byte(`{"a":1}`)},
	}}
	if err := exportbundle.Write(dir, b); err != nil {
		t.Fatal(err)
	}
	rb, m, err := exportbundle.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	return rb, m
}

func TestDryRunListsWhatWouldBeAdoptedAndSkipped(t *testing.T) {
	b, m := dryBundle(t)
	var digest string
	for _, e := range m.Entries {
		if e.Kind == "tenants" {
			digest = e.Digest
		}
	}
	var out bytes.Buffer
	err := dryRunImport(context.Background(), &out, fakeAdopted{"tenants": {"shop": {Digest: digest, NewID: "shop"}}}, b)
	got := out.String()
	if err != nil || !strings.Contains(got, "skip   tenants/shop") || !strings.Contains(got, "adopt  domains/example.org") ||
		!strings.Contains(got, "1 item(s) would be adopted") || !strings.Contains(got, "nothing was changed") {
		t.Fatalf("out=%q err=%v", got, err)
	}
}

func TestDryRunStopsOnAnItemAdoptedFromAnotherExport(t *testing.T) {
	b, _ := dryBundle(t)
	err := dryRunImport(context.Background(), &bytes.Buffer{}, fakeAdopted{"tenants": {"shop": {Digest: "other", NewID: "shop"}}}, b)
	if err == nil || !strings.Contains(err.Error(), "tenants/shop") {
		t.Fatalf("err = %v", err)
	}
}

func TestDryRunAndCheckExcludeEachOther(t *testing.T) {
	if _, err := runImport(t, "--check", "--dry-run", t.TempDir()); err == nil {
		t.Fatal("both modes ran")
	}
}

func writeFileForTest(p, s string) error { return os.WriteFile(p, []byte(s), 0o600) }
