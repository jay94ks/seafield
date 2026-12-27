// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/nodeseal"
)

// A node holds a certificate key for a removal's receipt only when it has the
// record's body and the key box of that body's certificate: either one missing
// makes it say so (Missing), and an entry that names no record is not held.
func TestHoldsLocallyCertKeyNeedsTheBodyAndTheBox(t *testing.T) {
	f := newHolderFixture(t)
	rec := f.record(7, "shop.example")
	r := &Runtime{reports: f.store.DB}
	r.controlPolicy.Cluster = f.store.Cluster
	need := nodeseal.Needed{Kind: control.HolderCertKey, Entry: nodeseal.Entry{ID: rec.ID.String()}}

	if r.holdsLocally(need) {
		t.Fatal("a node without the body holds the key")
	}
	body := f.body(rec, 1)
	if _, err := f.h.Put(f.store, rec, body, f.trust); err != nil {
		t.Fatal(err)
	}
	if r.holdsLocally(need) {
		t.Fatal("a node with the body but no key box holds the key")
	}
	store := nodeseal.BoltStore{DB: f.store.DB}
	it := certKeyItem(body.Certificate.Metadata.ID)
	if err := store.Put(it, []byte("sealed")); err != nil {
		t.Fatal(err)
	}
	if !r.holdsLocally(need) {
		t.Fatal("a node with the body and the box does not hold the key")
	}
	if r.holdsLocally(nodeseal.Needed{Kind: control.HolderCertKey, Entry: nodeseal.Entry{ID: "zz"}}) {
		t.Fatal("an entry that names no record is held")
	}
	if err := store.Delete(it); err != nil {
		t.Fatal(err)
	}
	if r.holdsLocally(need) {
		t.Fatal("a node whose box is gone still holds the key")
	}
}
