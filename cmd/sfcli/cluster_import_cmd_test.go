// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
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
	b := exportbundle.Bundle{ID: "b1", ImportCluster: [32]byte{9}, ImportEpoch: 2, SnapshotIndex: 9, SnapshotAt: 100, Items: []exportbundle.Item{
		{Kind: "domains", OldID: "example.org", OldRevision: 1, Data: []byte(`{"a":1}`)},
		{Kind: "secrets", OldID: "/db", OldRevision: 2, Data: []byte(`{"n":1}`), Boxes: []exportbundle.Box{{Voter: [32]byte{4}, Sealed: []byte("box")}}},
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
	b := exportbundle.Bundle{ID: "b1", ImportCluster: [32]byte{9}, ImportEpoch: 2, Items: []exportbundle.Item{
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
	var out bytes.Buffer
	err := dryRunImport(context.Background(), &out, fakeAdopted{"tenants": {"shop": {Digest: "other", NewID: "shop"}}}, b)
	if err == nil || !strings.Contains(out.String(), "stops: ") || !strings.Contains(out.String(), "tenants/shop") {
		t.Fatalf("err = %v out=%q", err, out.String())
	}
}

// Every item the import cannot take is listed in one run, so the operator
// empties the standby once and not once per item.
func TestDryRunListsEveryStoppingItemAtOnce(t *testing.T) {
	b, _ := dryBundle(t)
	var out bytes.Buffer
	err := dryRunImport(context.Background(), &out, fakeAdopted{
		"tenants": {"shop": {Digest: "other", NewID: "shop"}},
		"domains": {"example.org": {Digest: "other", NewID: "example.org"}},
	}, b)
	got := out.String()
	if err == nil || !strings.Contains(err.Error(), "2 item(s) stop the import") ||
		!strings.Contains(got, "tenants/shop") || !strings.Contains(got, "domains/example.org") ||
		strings.Count(got, "stops: ") != 2 {
		t.Fatalf("err = %v out=%q", err, got)
	}
}

func TestDryRunAndCheckExcludeEachOther(t *testing.T) {
	if _, err := runImport(t, "--check", "--dry-run", t.TempDir()); err == nil {
		t.Fatal("both modes ran")
	}
}

func writeFileForTest(p, s string) error { return os.WriteFile(p, []byte(s), 0o600) }

// crossLineBundle is a frozen bundle written by the 0.1.2.x exporter.
const crossLineBundle = "testdata/bundle-0.1.2"

func TestBundleFromThe012LineReadsAndPlansOnMain(t *testing.T) {
	// The fixture's facts are one per kind and not one cluster: its hosted
	// registry names a server (jay1) its nodes item does not carry, which is
	// the one thing the check reports after the summary.
	out, err := runImport(t, "--check", crossLineBundle)
	if err == nil || !strings.Contains(err.Error(), "1 reference(s)") || !strings.Contains(err.Error(), "registries/hosted/shop/r1 names the old node jay1") ||
		!strings.Contains(out, "snapshot index") || !strings.Contains(out, "sealed secret") {
		t.Fatalf("--check: out=%q err=%v", out, err)
	}
	b, m, err := exportbundle.Read(crossLineBundle)
	if err != nil || len(m.Entries) != len(exportbundle.Kinds) {
		t.Fatalf("read: entries=%d err=%v", len(m.Entries), err)
	}
	var dry bytes.Buffer
	if err := dryRunImport(context.Background(), &dry, fakeAdopted{}, b); err != nil {
		t.Fatalf("dry run: %v\n%s", err, dry.String())
	}
	if !strings.Contains(dry.String(), "would be adopted") || !strings.Contains(dry.String(), "nothing was changed") {
		t.Fatalf("dry run: %s", dry.String())
	}
	// Every kind of this line is one the importer plans, and in its order.
	plan, err := exportbundle.Plan(context.Background(), fakeAdopted{}, b)
	if err != nil || len(plan) != len(exportbundle.Kinds) {
		t.Fatalf("plan: %d steps err=%v", len(plan), err)
	}
}

func volumesOn(nodes ...string) []exportbundle.Item {
	var items []exportbundle.Item
	for i, n := range nodes {
		items = append(items, exportbundle.Item{Kind: "volumes", OldID: fmt.Sprintf("v%d", i+1), OldRevision: 1,
			Data: []byte(`{"Tenant":"shop","App":"web","ID":"data` + fmt.Sprint(i) + `","Node":"` + n + `","Native":"native-` + fmt.Sprint(i) + `","Owner":"owner-1"}`)})
	}
	return items
}

// The dry run asks the stop question of every node that holds a volume to be
// adopted, and lists the nodes where the old cluster still runs or where the
// old state root is missing: a missing path is a refusal, never "stopped".
func TestDryRunAsksTheStopQuestionPerVolumeNode(t *testing.T) {
	b := importBundle(t, volumesOn("jay1", "jay2", "jay1")...)
	f := newFake()
	var out bytes.Buffer
	err := dryRunImport(context.Background(), &out, importTarget{send: f}, b)
	got := out.String()
	if err != nil || !strings.Contains(got, "old cluster stopped on jay1 (/var/lib/sfc)") || !strings.Contains(got, "old cluster stopped on jay2 (/var/lib/sfc)") {
		t.Fatalf("out=%q err=%v", got, err)
	}
	stops := 0
	for _, q := range f.checks {
		if q.Stop() {
			stops++
		}
	}
	if stops != 2 {
		t.Fatalf("asked %d stop questions for 2 nodes: %+v", stops, f.checks)
	}
	if len(f.calls) != 0 {
		t.Fatalf("a dry run sent %v", f.calls)
	}

	// jay1's old state was moved aside and the path does not exist there.
	g := newFake()
	g.missingRoot = map[string]bool{"/mnt/old/sfc": true}
	out.Reset()
	old := oldCluster{Roots: map[string]string{"jay1": "/mnt/old/sfc"}}
	err = dryRunImport(context.Background(), &out, importTarget{send: g, old: old}, b)
	got = out.String()
	if err == nil || !strings.Contains(got, "NOT STOPPED on jay1 (/mnt/old/sfc): absent") || !strings.Contains(got, "old cluster stopped on jay2") || !strings.Contains(err.Error(), "1 node(s)") || !strings.Contains(err.Error(), "--old-root") {
		t.Fatalf("out=%q err=%v", got, err)
	}

	// The old sfcd still runs everywhere; a node that cannot be asked is not stopped either.
	h := newFake()
	h.oldRunning = true
	out.Reset()
	if err = dryRunImport(context.Background(), &out, importTarget{send: h}, b); err == nil || strings.Count(out.String(), "NOT STOPPED") != 2 || !strings.Contains(out.String(), "running") {
		t.Fatalf("out=%q err=%v", out.String(), err)
	}
	k := newFake()
	k.checkErr = errors.New("unavailable")
	out.Reset()
	if err = dryRunImport(context.Background(), &out, importTarget{send: k}, b); err == nil || !strings.Contains(out.String(), "could not be asked") {
		t.Fatalf("out=%q err=%v", out.String(), err)
	}
}

// A volume that is adopted already needs no proof: nothing is asked for it.
func TestDryRunAsksNothingForAnAdoptedVolume(t *testing.T) {
	b := importBundle(t, volumesOn("jay1")...)
	m, _ := b.Manifest()
	f := newFake()
	f.have["volumes"] = map[string]exportbundle.Adopted{"v1": {Digest: m.Entries[0].Digest, NewID: "new-v1"}}
	var out bytes.Buffer
	if err := dryRunImport(context.Background(), &out, importTarget{send: f}, b); err != nil || len(f.checks) != 0 || strings.Contains(out.String(), "stopped") {
		t.Fatalf("out=%q err=%v checks=%v", out.String(), err, f.checks)
	}
}

func TestOldStateOptionsAreCheckedBeforeAnythingIsAsked(t *testing.T) {
	for _, args := range [][]string{{"--old-root-node", "jay1"}, {"--old-root-node", "jay1=relative/dir"}, {"--old-root-node", "=/x"}} {
		cmd := clusterImportCommand(&globals{})
		fs := flag.NewFlagSet("import", flag.ContinueOnError)
		fs.SetOutput(&bytes.Buffer{})
		cmd.Flags(fs)
		if err := fs.Parse(args); err == nil {
			t.Fatalf("%v parsed", args)
		}
	}
	if _, err := runImport(t, "--check", "--old-root", "/x", crossLineBundle); err == nil {
		t.Fatal("--check took an old-state option")
	}
	if _, err := runImport(t, "--dry-run", "--old-root", "var/lib/sfc", crossLineBundle); err == nil {
		t.Fatal("a relative --old-root was accepted")
	}
	cmd := clusterImportCommand(&globals{})
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	cmd.Flags(fs)
	if err := fs.Parse([]string{"--old-root-node", "jay1=/mnt/old", "--old-root-node", "jay2=/mnt/o2", "--old-socket", "/run/old.sock"}); err != nil {
		t.Fatal(err)
	}
}

// The frozen 0.1.2 bundle carries a placeholder volume; with the shape the
// exporter writes (it names the node) its dry run asks the stop question for
// that node too.
func TestBundleFromThe012LineAsksTheStopQuestionOnDryRun(t *testing.T) {
	b, _, err := exportbundle.Read(crossLineBundle)
	if err != nil {
		t.Fatal(err)
	}
	for i := range b.Items {
		if b.Items[i].Kind == "volumes" {
			b.Items[i].Data = volumesOn("jay1")[0].Data
		}
	}
	f := newFake()
	var out bytes.Buffer
	err = dryRunImport(context.Background(), &out, importTarget{send: f}, b)
	// The frozen bundle's app document is a placeholder, which the image
	// check refuses as adopt-app does.
	if err == nil || !strings.Contains(out.String(), "UNREADABLE app shop/web") || !strings.Contains(out.String(), "old cluster stopped on jay1 (/var/lib/sfc)") {
		t.Fatalf("out=%q err=%v", out.String(), err)
	}
	f.oldRunning = true
	out.Reset()
	if err = dryRunImport(context.Background(), &out, importTarget{send: f}, b); err == nil || !strings.Contains(out.String(), "NOT STOPPED on jay1") {
		t.Fatalf("out=%q err=%v", out.String(), err)
	}
}

// The dry run says, once and only when the bundle has user credentials, that a
// stored credential is not written again although it is listed as adopt.
func TestDryRunExplainsStoredCredentialsOnlyWhenTheBundleHasThem(t *testing.T) {
	plain, _ := dryBundle(t)
	var out bytes.Buffer
	if err := dryRunImport(context.Background(), &out, fakeAdopted{}, plain); err != nil || strings.Contains(out.String(), "user-credentials:") {
		t.Fatalf("a bundle without credentials got the line: %q %v", out.String(), err)
	}
	with := importBundle(t, item("user-credentials", "vault/builtin/system/credentials/x@1", true))
	out.Reset()
	if err := dryRunImport(context.Background(), &out, importTarget{send: newFake()}, with); err != nil {
		t.Fatal(err)
	}
	if strings.Count(out.String(), "user-credentials: a credential whose verifier is stored already is not written again") != 1 {
		t.Fatalf("out = %q", out.String())
	}
}
