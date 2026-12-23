// SPDX-License-Identifier: Apache-2.0

package exportsnapshot

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/exportseal"
)

const secretValue = "S3CR3T-VALUE-DO-NOT-LEAK"

type fakeSrc struct {
	recs    map[string][]exportbundle.Record
	rev     uint64 // revision the second read reports for secrets/db
	missing []string
}

func (f *fakeSrc) Taken(context.Context) (uint64, uint64, error) { return 77, 1700000000000, nil }
func (f *fakeSrc) List(_ context.Context, k string) ([]exportbundle.Record, error) {
	return f.recs[k], nil
}
func (f *fakeSrc) IDs(_ context.Context, k string) ([]string, error) {
	var ids []string
	for _, r := range f.recs[k] {
		ids = append(ids, r.OldID)
	}
	return ids, nil
}
func (f *fakeSrc) Missing() []string { return f.missing }

type fakeSeal struct {
	rev   uint64
	after func() // runs once the seal call is done: the old cluster moves on
}

func (f fakeSeal) Seal(_ context.Context, rcpt [32]byte, reqs []exportbundle.SealRequest) ([]exportbundle.SealedBox, error) {
	var out []exportbundle.SealedBox
	for _, r := range reqs {
		box, err := exportseal.Seal(rcpt, r.AAD, []byte(secretValue))
		if err != nil {
			return nil, err
		}
		out = append(out, exportbundle.SealedBox{Kind: r.Kind, OldID: r.OldID, OldRevision: f.rev, Box: box})
	}
	if f.after != nil {
		f.after()
	}
	return out, nil
}

// fresh returns a Fresh that reads src again as a new moment.
func fresh(src *fakeSrc) func(context.Context) (exportbundle.Source, error) {
	return func(context.Context) (exportbundle.Source, error) { return src, nil }
}

func fixture() *fakeSrc {
	return &fakeSrc{recs: map[string][]exportbundle.Record{
		"domains": {{OldID: "example.org", OldRevision: 2, Data: []byte(`{"op":"domain-add"}`)}},
		"secrets": {{OldID: "/db", OldRevision: 5, Data: []byte(`{"name":"db"}`), HasSecret: true}},
	}}
}

func TestRunWritesABundleWithNoSecretOnDisk(t *testing.T) {
	pub, _, _ := exportseal.GenerateKey()
	out := filepath.Join(t.TempDir(), "bundle")
	rep, err := Run(context.Background(), fixture(), fakeSeal{rev: 5}, Options{BundleID: "b1", Recipient: pub, Fingerprint: Fingerprint(pub), Out: out, Fresh: fresh(fixture())})
	if err != nil || !rep.Written || rep.SnapshotIndex != 77 || rep.Counts["secrets"] != 1 {
		t.Fatalf("rep=%+v err=%v", rep, err)
	}
	filepath.Walk(out, func(p string, i os.FileInfo, _ error) error {
		if i != nil && i.Mode().IsRegular() {
			if b, _ := os.ReadFile(p); bytes.Contains(b, []byte(secretValue)) {
				t.Fatalf("plaintext secret in %s", p)
			}
		}
		return nil
	})
}

func TestRunRefusesAWrongFingerprintBeforeReadingAnything(t *testing.T) {
	pub, _, _ := exportseal.GenerateKey()
	out := filepath.Join(t.TempDir(), "bundle")
	_, err := Run(context.Background(), fixture(), fakeSeal{rev: 5}, Options{BundleID: "b1", Recipient: pub, Fingerprint: "00", Out: out})
	if !errors.Is(err, ErrFingerprint) {
		t.Fatalf("err=%v", err)
	}
	if _, e := os.Stat(out); e == nil {
		t.Fatal("a bundle directory exists after a refusal")
	}
}

func TestRunRefusesWhenAKindIsMissing(t *testing.T) {
	pub, _, _ := exportseal.GenerateKey()
	f := fixture()
	f.missing = []string{"apps"}
	_, err := Run(context.Background(), f, fakeSeal{rev: 5}, Options{BundleID: "b1", Recipient: pub, Fingerprint: Fingerprint(pub), Out: filepath.Join(t.TempDir(), "b")})
	if !errors.Is(err, ErrKindNotExportable) {
		t.Fatalf("err=%v", err)
	}
}

func TestRunRefusesAChangedSecretAndWritesNothing(t *testing.T) {
	pub, _, _ := exportseal.GenerateKey()
	out := filepath.Join(t.TempDir(), "bundle")
	_, err := Run(context.Background(), fixture(), fakeSeal{rev: 6}, Options{BundleID: "b1", Recipient: pub, Fingerprint: Fingerprint(pub), Out: out, Fresh: fresh(fixture())})
	var ch *exportbundle.ErrChanged
	if !errors.As(err, &ch) || len(ch.Items) != 1 {
		t.Fatalf("err=%v", err)
	}
	if _, e := os.Stat(out); e == nil {
		t.Fatal("a bundle was written for a changed export")
	}
}

func TestCheckCountsAndWritesNothing(t *testing.T) {
	pub, _, _ := exportseal.GenerateKey()
	out := filepath.Join(t.TempDir(), "bundle")
	rep, err := Run(context.Background(), fixture(), nil, Options{Recipient: pub, Fingerprint: Fingerprint(pub), Check: true, Out: out})
	if err != nil || rep.Written || rep.Counts["domains"] != 1 || rep.SnapshotIndex != 77 {
		t.Fatalf("rep=%+v err=%v", rep, err)
	}
	if _, e := os.Stat(out); e == nil {
		t.Fatal("--check wrote")
	}
}

func runMoved(t *testing.T, move func(*fakeSrc)) error {
	t.Helper()
	pub, _, _ := exportseal.GenerateKey()
	out := filepath.Join(t.TempDir(), "bundle")
	moved := fixture()
	move(moved)
	// The export reads the first moment; the old cluster moves on while it seals;
	// Fresh then reads the second moment.
	_, err := Run(context.Background(), fixture(), fakeSeal{rev: 5}, Options{BundleID: "b1", Recipient: pub, Fingerprint: Fingerprint(pub), Out: out, Fresh: fresh(moved)})
	if _, e := os.Stat(out); e == nil {
		t.Fatal("a bundle was written although the old cluster moved during the export")
	}
	return err
}

func TestRunFailsWhenAFactIsAddedDuringTheExport(t *testing.T) {
	err := runMoved(t, func(f *fakeSrc) {
		f.recs["domains"] = append(f.recs["domains"], exportbundle.Record{OldID: "new.org", OldRevision: 1, Data: []byte(`{}`)})
	})
	if err == nil {
		t.Fatal("an added fact went unnoticed")
	}
}

func TestRunFailsWhenAFactIsRemovedDuringTheExport(t *testing.T) {
	if err := runMoved(t, func(f *fakeSrc) { delete(f.recs, "domains") }); err == nil {
		t.Fatal("a removed fact went unnoticed")
	}
}

func TestRunReadsFreshOnlyAfterTheLastSeal(t *testing.T) {
	pub, _, _ := exportseal.GenerateKey()
	var log []string
	f := fixture()
	fr := func(context.Context) (exportbundle.Source, error) { log = append(log, "fresh"); return f, nil }
	seal := fakeSeal{rev: 5, after: func() { log = append(log, "sealed") }}
	if _, err := Run(context.Background(), f, seal, Options{BundleID: "b1", Recipient: pub, Fingerprint: Fingerprint(pub), Out: filepath.Join(t.TempDir(), "b"), Fresh: fr}); err != nil {
		t.Fatal(err)
	}
	if len(log) != 2 || log[0] != "sealed" || log[1] != "fresh" {
		t.Fatalf("order = %v", log)
	}
}

func TestRunWithoutAFreshReadRefuses(t *testing.T) {
	pub, _, _ := exportseal.GenerateKey()
	out := filepath.Join(t.TempDir(), "bundle")
	if _, err := Run(context.Background(), fixture(), fakeSeal{rev: 5}, Options{BundleID: "b1", Recipient: pub, Fingerprint: Fingerprint(pub), Out: out}); err == nil {
		t.Fatal("ran without a fresh read")
	}
	if _, e := os.Stat(out); e == nil {
		t.Fatal("wrote anyway")
	}
}

func TestCheckWithASealerRunsTheWholeSealAndReadBackAndWritesNothing(t *testing.T) {
	pub, _, _ := exportseal.GenerateKey()
	out := filepath.Join(t.TempDir(), "bundle")
	rep, err := Run(context.Background(), fixture(), fakeSeal{rev: 5}, Options{BundleID: "b1", Recipient: pub, Fingerprint: Fingerprint(pub), Check: true, Out: out, Fresh: fresh(fixture())})
	if err != nil || rep.Written || rep.Counts["secrets"] != 1 {
		t.Fatalf("rep=%+v err=%v", rep, err)
	}
	if _, e := os.Stat(out); e == nil {
		t.Fatal("--check wrote")
	}
	// A secret that moved while the check sealed it is caught, as in a real export.
	_, err = Run(context.Background(), fixture(), fakeSeal{rev: 6}, Options{BundleID: "b1", Recipient: pub, Fingerprint: Fingerprint(pub), Check: true, Fresh: fresh(fixture())})
	var ch *exportbundle.ErrChanged
	if !errors.As(err, &ch) {
		t.Fatalf("err=%v", err)
	}
}
