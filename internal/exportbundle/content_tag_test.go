// SPDX-License-Identifier: Apache-2.0

package exportbundle

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/exportseal"
)

func digestsOf(t *testing.T, b Bundle) map[string]string {
	t.Helper()
	m, err := b.Manifest()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, e := range m.Entries {
		out[e.Kind+"/"+e.OldID] = e.Digest
	}
	return out
}

// Two exports of the same state: every box is new, every item digest is the
// same, for the sealed kinds and the plain ones. One changed value changes
// exactly one digest.
func TestTwoExportsOfTheSameStateHaveTheSameItemDigests(t *testing.T) {
	rec, _ := voters(t)
	exportOnce := func(src *fakeSource, sl *fakeSealer, id string) Bundle {
		b, _, err := Export(context.Background(), src, sl, id, rec)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	src, sl := newFake()
	first, second := exportOnce(src, sl, "bundle-a"), exportOnce(src, sl, "bundle-b")
	d1, d2 := digestsOf(t, first), digestsOf(t, second)
	sealed := 0
	for i, it := range first.Items {
		if len(it.Boxes) == 0 {
			continue
		}
		sealed++
		if it.Tag == "" {
			t.Fatalf("%s/%s: sealed without a tag", it.Kind, it.OldID)
		}
		if bytes.Equal(it.Boxes[0].Sealed, second.Items[i].Boxes[0].Sealed) {
			t.Fatalf("%s/%s: two exports gave the same box", it.Kind, it.OldID)
		}
	}
	if sealed != 2 {
		t.Fatalf("%d sealed items, want 2 (a certificate and a secret)", sealed)
	}
	for k, d := range d1 {
		if d2[k] != d {
			t.Fatalf("%s digests differently in a second export of the same state", k)
		}
	}
	sl.values["secrets/db"] = secretMarker + "-rotated"
	third := exportOnce(src, sl, "bundle-c")
	d3 := digestsOf(t, third)
	var changed []string
	for k, d := range d1 {
		if d3[k] != d {
			changed = append(changed, k)
		}
	}
	if len(changed) != 1 || changed[0] != "secrets/db" {
		t.Fatalf("changed items: %v, want only secrets/db", changed)
	}
}

// A box is bound to its item and its tag: it does not open as another item's,
// nor next to another tag.
func TestASwappedBoxOrTagDoesNotOpen(t *testing.T) {
	rec, privs := voters(t)
	src, sl := newFake()
	b, _, err := Export(context.Background(), src, sl, "bundle-a", rec)
	if err != nil {
		t.Fatal(err)
	}
	var cert, secret Item
	for _, it := range b.Items {
		switch it.Kind {
		case "certs":
			cert = it
		case "secrets":
			secret = it
		}
	}
	bound := BoundID("bundle-a", rec.Cluster, rec.Epoch)
	if _, err := exportseal.Open(privs[0], AAD(cert, bound, rec.Voters[0].Seal), cert.Boxes[0].Sealed); err != nil {
		t.Fatal("the item's own box does not open", err)
	}
	swapped := cert
	swapped.Boxes = secret.Boxes
	if _, err := exportseal.Open(privs[0], AAD(swapped, bound, rec.Voters[0].Seal), swapped.Boxes[0].Sealed); err == nil {
		t.Fatal("a box of the secret opened as the certificate's")
	}
	retagged := cert
	retagged.Tag = secret.Tag
	if _, err := exportseal.Open(privs[0], AAD(retagged, bound, rec.Voters[0].Seal), cert.Boxes[0].Sealed); err == nil {
		t.Fatal("a box opened next to another item's tag")
	}
	untagged := cert
	untagged.Tag = ""
	if _, err := exportseal.Open(privs[0], AAD(untagged, bound, rec.Voters[0].Seal), cert.Boxes[0].Sealed); err == nil {
		t.Fatal("a box opened without its tag")
	}
}

// The old cluster must answer with a tag, and every voter the same one.
func TestAnExportRefusesAnAnswerWithoutATagOrWithTwoTags(t *testing.T) {
	rec, _ := voters(t)
	src, sl := newFake()
	sl.retag = func(int, SealRequest, string) string { return "" }
	if _, _, err := Export(context.Background(), src, sl, "bundle-a", rec); err == nil || !errors.Is(err, ErrSource) || !strings.Contains(err.Error(), "without a content tag") {
		t.Fatalf("err = %v", err)
	}
	src, sl = newFake()
	sl.retag = func(call int, _ SealRequest, tag string) string {
		if call == 2 { // the second voter answers with another tag
			return strings.Repeat("ab", 32)
		}
		return tag
	}
	if _, _, err := Export(context.Background(), src, sl, "bundle-a", rec); err == nil || !strings.Contains(err.Error(), "different content tags") {
		t.Fatalf("err = %v", err)
	}
}

// Neither the plaintext nor the old cluster's key reaches a file of the bundle,
// and a tag on an item with nothing sealed is refused.
func TestTheBundleHoldsNoPlaintextAndATagNeedsASealedValue(t *testing.T) {
	rec, _ := voters(t)
	src, sl := newFake()
	b, _, err := Export(context.Background(), src, sl, "bundle-a", rec)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "o")
	if err := Write(dir, b); err != nil {
		t.Fatal(err)
	}
	files, _ := os.ReadDir(dir)
	for _, f := range files {
		raw, _ := os.ReadFile(filepath.Join(dir, f.Name()))
		for _, secret := range []string{secretMarker, keyMarker, "test export key"} {
			if bytes.Contains(raw, []byte(secret)) {
				t.Fatalf("%s holds %q", f.Name(), secret)
			}
		}
	}
	for i, it := range b.Items {
		if len(it.Boxes) == 0 {
			b.Items[i].Tag = strings.Repeat("0", TagSize)
			if err := b.Check(); err == nil {
				t.Fatal("a tag on an item with no sealed value passed Check")
			}
			return
		}
	}
	t.Fatal("no plain item in the fake")
}

// voters is a window with two voters, each with its own seal key.
func voters(t *testing.T) (Recipients, []*exportseal.PrivateKey) {
	t.Helper()
	rec := Recipients{Cluster: sampleCluster, Epoch: sampleEpoch}
	var privs []*exportseal.PrivateKey
	for i := range 2 {
		pub, priv, err := exportseal.GenerateKey()
		if err != nil {
			t.Fatal(err)
		}
		id := sampleVoter
		id[0] += byte(i)
		rec.Voters = append(rec.Voters, Voter{Key: id, Seal: pub})
		privs = append(privs, priv)
	}
	return rec, privs
}

// A second import of a bundle exported again from an unchanged cluster: every
// sealed box is new, the tags are the same, so nothing is adopted and the
// target sees no call at all. A changed secret is replaced, only it.
func TestASecondImportOfAnUnchangedSealedBundleWritesNothing(t *testing.T) {
	rec, _ := voters(t)
	src, sl := newFake()
	exportOnce := func(id string) Bundle {
		b, _, err := Export(context.Background(), src, sl, id, rec)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	first := exportOnce("bundle-a")
	tg := &fakeTarget{}
	if _, err := Import(context.Background(), tg, first); err != nil {
		t.Fatal(err)
	}
	done := len(tg.calls)
	if done == 0 {
		t.Fatal("the first import adopted nothing")
	}
	steps, err := Import(context.Background(), tg, exportOnce("bundle-b"))
	if err != nil || len(tg.calls) != done {
		t.Fatalf("a second import of the same state made %d calls: %v", len(tg.calls)-done, err)
	}
	for _, s := range steps {
		if s.Action != "skip" {
			t.Fatalf("%s/%s: %s, want skip", s.Kind, s.OldID, s.Action)
		}
	}
	sl.values["secrets/db"] = secretMarker + "-rotated"
	tg.calls = nil
	// Only the rotated secret differs: the import stops at it by name (a
	// secret cannot be replaced yet) and the unchanged sealed certificate is
	// not touched.
	_, err = Import(context.Background(), tg, exportOnce("bundle-c"))
	if err == nil || !strings.Contains(err.Error(), "secrets/db") || strings.Contains(err.Error(), "certs/c1") || len(tg.calls) != 0 {
		t.Fatalf("a rotated secret: err = %v, calls = %v", err, tg.calls)
	}
}

// untagged is the sample bundle as a build without content tags exported it.
func untagged(t *testing.T) Bundle {
	t.Helper()
	b, _ := sampleBundle(t)
	for i := range b.Items {
		b.Items[i].Tag = ""
	}
	return b
}

// The same untagged bundle run again is the same import: an import that broke
// off half way continues with the same command, and a complete one adopts
// nothing again.
func TestAnUntaggedBundleRunAgainContinuesAndSkips(t *testing.T) {
	b := untagged(t)
	tg := &fakeTarget{refuse: "secrets/db-password"}
	if _, err := Import(context.Background(), tg, b); err == nil {
		t.Fatal("the refusal did not stop the import")
	}
	adopted := len(tg.calls)
	if !slices.Contains(tg.calls, "certs/c1") || slices.Contains(tg.calls, "secrets/db-password") {
		t.Fatalf("the first run did not stop between the certificate and the secret: %v", tg.calls)
	}
	tg.refuse = ""
	if _, err := Import(context.Background(), tg, b); err != nil {
		t.Fatalf("the same bundle could not be continued: %v", err)
	}
	if len(tg.calls) != 6 || slices.Index(tg.calls, "certs/c1") >= adopted {
		t.Fatalf("calls = %v, want the six items once each", tg.calls)
	}
	if _, err := Import(context.Background(), tg, b); err != nil || len(tg.calls) != 6 {
		t.Fatalf("a complete import was not skipped: %v %v", err, tg.calls)
	}
}

// Another export without tags carries new boxes: a changed value cannot be told
// from a new box, so the import stops naming the item and makes no call.
func TestAnotherUntaggedExportOfASealedItemIsRefusedByName(t *testing.T) {
	b := untagged(t)
	tg := &fakeTarget{}
	if _, err := Import(context.Background(), tg, b); err != nil {
		t.Fatal(err)
	}
	done := len(tg.calls)
	again := untagged(t) // sealed anew: other boxes
	_, err := Import(context.Background(), tg, again)
	if err == nil || !errors.Is(err, ErrImport) || !strings.Contains(err.Error(), "without content tags") || !strings.Contains(err.Error(), "certs/c1") {
		t.Fatalf("err = %v", err)
	}
	if len(tg.calls) != done {
		t.Fatal("the import adopted something before refusing")
	}
}

// removingTarget takes back an adopted item but cannot change one in place.
type removingTarget struct {
	replacingTarget
	remove map[string]bool
}

func (r *removingTarget) CanRemove(kind string) bool { return r.remove[kind] }

// A kind that can only be taken back (a certificate): a renewed one is a new
// item and the old one is removed; a changed item under the same ID stops the
// plan by name, before any call.
func TestARemoveOnlyKindRemovesWhatIsGoneAndRefusesAChangeByName(t *testing.T) {
	first, _ := sampleBundle(t)
	tg := &removingTarget{replacingTarget: replacingTarget{kinds: map[string]bool{}}, remove: map[string]bool{"certs": true}}
	for _, it := range first.Items {
		if it.Kind != "certs" {
			tg.kinds[it.Kind] = true
		}
	}
	if _, err := Import(context.Background(), tg, first); err != nil {
		t.Fatal(err)
	}
	// Renewed: the old certificate is gone from the bundle, a new one is there.
	renewed := first
	renewed.ID = "second"
	renewed.Items = nil
	for _, it := range first.Items {
		if it.Kind == "certs" {
			it.OldID = "c2"
			it.Boxes = slices.Clone(it.Boxes)
			it.Tag = strings.Repeat("e", TagSize)
		}
		renewed.Items = append(renewed.Items, it)
	}
	steps, err := Plan(context.Background(), tg, renewed)
	if err != nil {
		t.Fatal(err)
	}
	var adopted, removed bool
	for _, s := range steps {
		adopted = adopted || s.Action == "adopt" && s.Kind == "certs" && s.OldID == "c2"
		removed = removed || s.Action == "remove" && s.Kind == "certs" && s.OldID == "c1"
	}
	if !adopted || !removed {
		t.Fatalf("steps = %+v", steps)
	}
	// Changed under the same ID: refused by name, nothing called.
	calls := len(tg.calls)
	changed := first
	changed.ID = "third"
	changed.Items = slices.Clone(first.Items)
	for i := range changed.Items {
		if changed.Items[i].Kind == "certs" {
			changed.Items[i].Data = []byte(`{"domain":"example.org","more":1}`)
		}
	}
	if _, err = Plan(context.Background(), tg, changed); err == nil || !strings.Contains(err.Error(), "certs/c1") {
		t.Fatalf("err = %v", err)
	}
	if len(tg.calls) != calls {
		t.Fatal("the plan called the target")
	}
}
