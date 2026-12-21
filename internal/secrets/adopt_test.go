// SPDX-License-Identifier: Apache-2.0

package secrets

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func adoptDigest(n byte) string { return strings.Repeat(string("0123456789abcdef"[n%16]), 64) }

// Objects of an export register under their old IDs in any order, each in the
// place its parent's old order gives it; the same item again changes nothing,
// another item for a taken ID is refused, and a secret counts as adopted only
// once its value exists.
func TestAdoptKeepsOldOrderWhateverTheArrivalOrder(t *testing.T) {
	f := makeFixture(t)
	tree, err := NewTree(f.t.cluster, "", "root")
	tree = mustTree(t, tree, err)
	rootItem := Object{ID: "root", Kind: Group}
	if tree, err = tree.AdoptRoot(f.c, "admin", rootItem, Adoption{ExportDigest: adoptDigest(1), OldID: "/root", OldRevision: 4}); err != nil {
		t.Fatal(err)
	}
	if _, err = tree.AdoptRoot(f.c, "admin", rootItem, Adoption{ExportDigest: adoptDigest(1), OldID: "/root"}); !errors.Is(err, ErrAdoptAlready) {
		t.Fatal("the root again:", err)
	}
	if _, err = tree.AdoptRoot(f.c, "admin", rootItem, Adoption{ExportDigest: adoptDigest(2), OldID: "/root"}); !errors.Is(err, ErrAdoptExists) {
		t.Fatal("the root from another export:", err)
	}
	// The group holds three children in the old order c, a, b.
	group := Object{ID: "shop", Parent: "root", Kind: Group}
	if tree, err = tree.Adopt(f.c, "admin", group, Adoption{ExportDigest: adoptDigest(3), OldID: "/shop", Order: []string{"c", "a", "b"}}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"b", "c", "a"} { // another order than the old one
		o := Object{ID: id, Parent: "shop", Kind: Secret, Reference: Reference{Keys: []string{"PASSWORD", "USER"}}}
		if tree, err = tree.Adopt(f.c, "admin", o, Adoption{ExportDigest: adoptDigest(5), OldID: "/" + id, OldRevision: 9}); err != nil {
			t.Fatal(id, err)
		}
	}
	shop, _ := tree.Object("shop")
	if !slices.Equal(shop.Entries, []string{"c", "a", "b"}) {
		t.Fatal("the old order was not kept:", shop.Entries)
	}
	got, _ := tree.Object("a")
	if got.Status != ReferencePending || got.Reference.Profile != BuiltinProfile || got.Reference.Object != "a" || got.Adopted == nil || got.Adopted.OldRevision != 9 {
		t.Fatalf("an adopted secret: %+v", got)
	}
	// No value yet: not listed as adopted. The groups are.
	list := tree.Adopted()
	if _, ok := list["/a"]; ok || len(list) != 2 {
		t.Fatal("an adopted secret with no value was listed", list)
	}
	// The same item changes nothing; another item for the ID is refused.
	if _, err = tree.Adopt(f.c, "admin", Object{ID: "a", Parent: "shop", Kind: Secret, Reference: Reference{Keys: []string{"PASSWORD", "USER"}}}, Adoption{ExportDigest: adoptDigest(5), OldID: "/a"}); !errors.Is(err, ErrAdoptAlready) {
		t.Fatal("the same item again:", err)
	}
	if _, err = tree.Adopt(f.c, "admin", Object{ID: "a", Parent: "shop", Kind: Secret, Reference: Reference{Keys: []string{"X"}}}, Adoption{ExportDigest: adoptDigest(6), OldID: "/a"}); !errors.Is(err, ErrAdoptExists) {
		t.Fatal("another item for a taken ID:", err)
	}
	// Refused: a child the parent's old order does not list, a missing parent,
	// a builtin secret carried as a reference, and a narrower actor.
	if _, err = tree.Adopt(f.c, "admin", Object{ID: "d", Parent: "shop", Kind: Secret, Reference: Reference{Keys: []string{"K"}}}, Adoption{ExportDigest: adoptDigest(7), OldID: "/d"}); !errors.Is(err, ErrAdoptOrder) {
		t.Fatal("a child outside the old order:", err)
	}
	if _, err = tree.Adopt(f.c, "admin", Object{ID: "e", Parent: "nowhere", Kind: Secret, Reference: Reference{Keys: []string{"K"}}}, Adoption{ExportDigest: adoptDigest(8), OldID: "/e"}); !errors.Is(err, ErrAdoptParent) {
		t.Fatal("a missing parent:", err)
	}
	if _, err = tree.Adopt(f.c, "admin", Object{ID: "g", Parent: "root", Kind: Secret, Reference: Reference{Profile: BuiltinProfile, Object: "g", Revision: 3, Keys: []string{"K"}}}, Adoption{ExportDigest: adoptDigest(9), OldID: "/g"}); err == nil {
		t.Fatal("a builtin value was carried as a reference")
	}
	if _, err = tree.Adopt(f.c, "alice", Object{ID: "h", Parent: "root", Kind: Group}, Adoption{ExportDigest: adoptDigest(10), OldID: "/h"}); err == nil {
		t.Fatal("a cluster realm adoption by a workspace manager")
	}
	// An external provider's secret is carried as a published reference.
	ext := Object{ID: "vaulted", Parent: "root", Kind: Secret, Reference: Reference{Profile: "vault", Object: "system/x", Revision: 4, Keys: []string{"KEY"}}}
	if tree, err = tree.Adopt(f.c, "admin", ext, Adoption{ExportDigest: adoptDigest(11), OldID: "/vaulted"}); err != nil {
		t.Fatal(err)
	}
	if o, _ := tree.Object("vaulted"); o.Status != Active || tree.Adopted()["/vaulted"].ID != "vaulted" {
		t.Fatalf("an external reference: %+v", o)
	}
	// The tree survives its own encoding with the provenance.
	raw, err := tree.Encode()
	if err != nil {
		t.Fatal(err)
	}
	back, err := DecodeTree(raw)
	if err != nil {
		t.Fatal("decode:", err)
	}
	if o, _ := back.Object("shop"); o.Adopted == nil || !slices.Equal(o.Adopted.Order, []string{"c", "a", "b"}) {
		t.Fatalf("provenance lost: %+v", o.Adopted)
	}
}
