// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/nodeseal"
	"github.com/jay94ks/seafield/internal/observability"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

func archiveNode(t *testing.T, store nodeseal.BoltStore, seed byte) *nodeseal.Node {
	t.Helper()
	key, err := nodeseal.NewKey(bytes.Repeat([]byte{seed}, 32))
	if err != nil {
		t.Fatal(err)
	}
	return &nodeseal.Node{Self: [32]byte{seed}, Key: key, Store: store}
}

func archiveBinding(id string) control.VolumeArchiveBinding {
	return control.VolumeArchiveBinding{Schema: 1, ID: id, Scope: volumes.Scope{Tenant: "t", App: "a", ID: "data"}, Admin: [32]byte{9}}
}

// The owner node keeps an archive's data key as its own sealed item and opens it
// again; another node, another archive, or a node whose store lost the item
// has no key (the archive waits, it does not fail).
func TestArchiveKeyIsTheOwnersItem(t *testing.T) {
	store := pruneStore(t)
	owner := archiveNode(t, store, 1)
	b := archiveBinding("a-1")
	k := bytes.Repeat([]byte{7}, 32)
	if err := keepArchiveKey(owner, store, b, 12, k); err != nil {
		t.Fatal(err)
	}
	got, err := openArchiveKey(owner, store, b)
	if err != nil || !bytes.Equal(got, k) {
		t.Fatal("the owner cannot open its archive key", err)
	}
	if _, err := openArchiveKey(owner, store, archiveBinding("a-2")); !errors.Is(err, errArchiveKeyMissing) {
		t.Fatal("another archive opened with this key", err)
	}
	// The same store seen by a node with another seal key (a reinstalled node
	// or a moved disk): the box does not open.
	if _, err := openArchiveKey(archiveNode(t, store, 2), store, b); !errors.Is(err, errArchiveKeyMissing) {
		t.Fatal("a node with another seal key opened the archive key", err)
	}
	empty := pruneStore(t)
	if _, err := openArchiveKey(archiveNode(t, empty, 1), empty, b); !errors.Is(err, errArchiveKeyMissing) {
		t.Fatal("an empty store opened the archive key", err)
	}
	if errors.Is(errArchiveKeyMissing, errArchiveRefused) {
		t.Fatal("a missing key must wait, not end the archive")
	}
	// A repack of the same archive replaces the item instead of keeping two.
	if err := keepArchiveKey(owner, store, b, 20, k); err != nil {
		t.Fatal(err)
	}
	if got := store.List(archiveKeyKind); len(got) != 1 || got[0].Revision != 20 {
		t.Fatal("a repack left more than one item", got)
	}
}

// The sweep deletes a key when its archive ended or is gone from a view that has
// seen it, and never one for a running pack or one a stale view cannot judge.
func TestArchiveKeysAreSweptWhenTheirArchiveEnds(t *testing.T) {
	store := pruneStore(t)
	owner := archiveNode(t, store, 1)
	phases := map[string]string{}
	add := func(id, phase string, rev uint64) nodeseal.Item {
		b := archiveBinding(id)
		if err := keepArchiveKey(owner, store, b, rev, bytes.Repeat([]byte{1}, 32)); err != nil {
			t.Fatal(err)
		}
		it, _ := findArchiveKey(store, b)
		if phase != "" {
			phases[it.ID] = phase
		}
		return it
	}
	packing, archived, restored, discarded, failed := add("a-pack", "Packing", 10), add("a-arch", "Archived", 10), add("a-rest", "Restored", 10), add("a-disc", "Discarded", 10), add("a-fail", "Failed", 10)
	goneOld, goneNew := add("a-gone-old", "", 10), add("a-gone-new", "", 50)
	if n := sweepArchiveKeys(store, phases, 20); n != 4 {
		t.Fatalf("%d deleted, want the restored, discarded, failed and the gone one seen at revision 20", n)
	}
	for _, kept := range []nodeseal.Item{packing, archived, goneNew} {
		if !has(store, kept) {
			t.Fatal("a key still needed was deleted", kept.ID)
		}
	}
	for _, deleted := range []nodeseal.Item{restored, discarded, failed, goneOld} {
		if has(store, deleted) {
			t.Fatal("a key of an ended archive stayed", deleted.ID)
		}
	}
	// A later view that has seen revision 50 and lost that row deletes it.
	if n := sweepArchiveKeys(store, phases, 60); n != 1 || has(store, goneNew) {
		t.Fatal("a row gone from a newer view kept its key", n)
	}
}

// A restore that finds no data key waits and says why in this node's live wait
// list (with the archive's tenant and id, no key or error text); the pass that
// finds the key clears it, and so does the sweep once the archive is no longer
// Restoring.
func TestRestoreWithoutTheDataKeyIsAWaitTheHostReportCarries(t *testing.T) {
	store := pruneStore(t)
	owner := archiveNode(t, store, 1)
	r := &Runtime{reports: store.DB}
	b := archiveBinding("a-1")
	if _, err := r.openRestoreKey(owner, b); !errors.Is(err, errArchiveKeyMissing) {
		t.Fatal("a node with no key opened one", err)
	}
	got := r.archiveWaits.list()
	if len(got) != 1 || got[0] != (observability.ArchiveWait{Tenant: "t", ID: "a-1", Code: "ARCHIVE_KEY_MISSING"}) {
		t.Fatalf("waits %+v", got)
	}
	if err := keepArchiveKey(owner, store, b, 12, bytes.Repeat([]byte{7}, 32)); err != nil {
		t.Fatal(err)
	}
	key, err := r.openRestoreKey(owner, b)
	if err != nil {
		t.Fatal(err)
	}
	clear(key)
	if r.archiveWaits.list() != nil {
		t.Fatal("the wait outlived the pass that found the key")
	}
	// The key goes again; the sweep drops the wait when no committed archive is Restoring.
	if err := store.Delete(archiveKeyItem(b, 12)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.openRestoreKey(owner, b); err == nil {
		t.Fatal("a deleted key opened")
	}
	r.archiveWaits.keepRestoring(control.Volumes{})
	if r.archiveWaits.list() != nil {
		t.Fatal("a wait stayed for an archive that is not Restoring")
	}
}
