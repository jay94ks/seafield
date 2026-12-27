// SPDX-License-Identifier: Apache-2.0

package exportopen

import (
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/exportseal"
)

type voter struct {
	key  [32]byte
	pub  [32]byte
	priv *exportseal.PrivateKey
}

func newVoter(t *testing.T, id byte) voter {
	t.Helper()
	pub, priv, err := exportseal.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	return voter{key: [32]byte{id}, pub: pub, priv: priv}
}

// sealFor makes an adoption of one secret with a box for each voter, sealed the
// way the exporter does.
func sealFor(t *testing.T, cluster [32]byte, epoch uint64, voters ...voter) exportbundle.Adoption {
	t.Helper()
	a := exportbundle.Adoption{Kind: "secrets", OldID: "db", BundleID: "b1", ImportCluster: cluster, ImportEpoch: epoch, Data: []byte(`{"name":"db"}`)}
	item := exportbundle.Item{Kind: a.Kind, OldID: a.OldID, Data: a.Data}
	for _, v := range voters {
		box, err := exportseal.Seal(v.pub, exportbundle.AAD(item, exportbundle.BoundID(a.BundleID, cluster, epoch), v.pub), []byte("the value"))
		if err != nil {
			t.Fatal(err)
		}
		a.Boxes = append(a.Boxes, exportbundle.Box{Voter: v.key, Sealed: box})
	}
	return a
}

func TestEachVoterOpensItsOwnBoxAndNoOtherVoterDoes(t *testing.T) {
	a, b := newVoter(t, 1), newVoter(t, 2)
	ad := sealFor(t, [32]byte{5}, 2, a, b)
	for _, v := range []voter{a, b} {
		if p, err := Open(ad, v.key, v.priv); err != nil || string(p) != "the value" {
			t.Fatalf("voter %d: %q %v", v.key[0], p, err)
		}
	}
	// A voter's key does not open another voter's box, even when asked for it.
	if _, err := Open(ad, b.key, a.priv); !errors.Is(err, ErrOpen) {
		t.Fatalf("another voter's box opened: %v", err)
	}
}

// The one fixed refusal for an item with no box for this voter.
func TestNoBoxForThisVoterIsOneFixedRefusal(t *testing.T) {
	a, late := newVoter(t, 1), newVoter(t, 3)
	ad := sealFor(t, [32]byte{5}, 2, a)
	if _, err := Open(ad, late.key, late.priv); !errors.Is(err, ErrNoBox) {
		t.Fatalf("%v", err)
	}
	if _, err := Open(exportbundle.Adoption{}, late.key, late.priv); !errors.Is(err, ErrNoBox) {
		t.Fatalf("an item with no boxes: %v", err)
	}
}

// The box AAD changes with the import window (cluster and epoch), the bundle,
// the item and the voter, so a box moved to any other place does not open.
func TestTheBoxAADChangesWithEpochClusterBundleItemAndVoter(t *testing.T) {
	a, b := newVoter(t, 1), newVoter(t, 2)
	ad := sealFor(t, [32]byte{5}, 2, a)
	moved := map[string]func(x *exportbundle.Adoption){
		"epoch":   func(x *exportbundle.Adoption) { x.ImportEpoch = 3 },
		"cluster": func(x *exportbundle.Adoption) { x.ImportCluster = [32]byte{6} },
		"bundle":  func(x *exportbundle.Adoption) { x.BundleID = "b2" },
		"item":    func(x *exportbundle.Adoption) { x.OldID = "other" },
		"data":    func(x *exportbundle.Adoption) { x.Data = []byte(`{"name":"other"}`) },
		"voter's seal key": func(x *exportbundle.Adoption) {
			x.Boxes[0].Voter = b.key // listed under the other voter, which holds another seal key
		},
	}
	for name, change := range moved {
		x := ad
		x.Boxes = append([]exportbundle.Box(nil), ad.Boxes...)
		change(&x)
		voterKey, key := a.key, a.priv
		if name == "voter's seal key" {
			voterKey, key = b.key, b.priv
		}
		if _, err := Open(x, voterKey, key); !errors.Is(err, ErrOpen) {
			t.Fatalf("a box opened after its %s changed: %v", name, err)
		}
	}
	if exportbundle.BoundID("b", [32]byte{1}, 1) == exportbundle.BoundID("b", [32]byte{1}, 2) || exportbundle.BoundID("b", [32]byte{1}, 1) == exportbundle.BoundID("b", [32]byte{2}, 1) {
		t.Fatal("the bound id does not change with the window")
	}
	item := exportbundle.Item{Kind: "secrets", OldID: "db", Data: []byte(`{}`)}
	if string(exportbundle.AAD(item, "b", a.pub)) == string(exportbundle.AAD(item, "b", b.pub)) {
		t.Fatal("the AAD does not change with the voter's seal key")
	}
}
