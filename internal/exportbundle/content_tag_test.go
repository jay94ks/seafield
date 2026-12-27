// SPDX-License-Identifier: Apache-2.0

package exportbundle

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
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
		b, _, err := ExportBoxes(context.Background(), src, sl, id, rec)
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
	b, _, err := ExportBoxes(context.Background(), src, sl, "bundle-a", rec)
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
	sl.retag = func(int, string) string { return "" }
	if _, _, err := ExportBoxes(context.Background(), src, sl, "bundle-a", rec); err == nil || !errors.Is(err, ErrSource) || !strings.Contains(err.Error(), "without a content tag") {
		t.Fatalf("err = %v", err)
	}
	src, sl = newFake()
	sl.retag = func(call int, tag string) string {
		if call == 2 { // the second voter answers the certificate with another tag
			return strings.Repeat("ab", 32)
		}
		return tag
	}
	if _, _, err := ExportBoxes(context.Background(), src, sl, "bundle-a", rec); err == nil || !strings.Contains(err.Error(), "different content tags") {
		t.Fatalf("err = %v", err)
	}
}

// Neither the plaintext nor the old cluster's key reaches a file of the bundle,
// and a tag on an item with nothing sealed is refused.
func TestTheBundleHoldsNoPlaintextAndATagNeedsASealedValue(t *testing.T) {
	rec, _ := voters(t)
	src, sl := newFake()
	b, _, err := ExportBoxes(context.Background(), src, sl, "bundle-a", rec)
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
