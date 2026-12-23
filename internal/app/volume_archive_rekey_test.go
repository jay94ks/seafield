// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/clusterbackup"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/nodeseal"
	"github.com/jay94ks/seafield/internal/storage"
	"github.com/jay94ks/seafield/internal/volumearchive"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

type rekeyNode struct {
	r     *Runtime
	store *archiveStore
	j     control.VolumeArchive
	key   []byte
	seal  *nodeseal.Key
}

// A node with a real package (sealed header and data) in a directory, an
// identity and a store: what the owner has when an administrator gives the
// key back.
func newRekeyNode(t *testing.T) rekeyNode {
	t.Helper()
	id, err := identity.Create(filepath.Join(t.TempDir(), "id"))
	if err != nil {
		t.Fatal(err)
	}
	db, err := storage.Open(filepath.Join(t.TempDir(), "o.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	admin, err := clusterbackup.NewRecipient()
	if err != nil {
		t.Fatal(err)
	}
	scope := volumes.Scope{Cluster: [32]byte{7}, Tenant: "t", App: "a", ID: "data", Generation: 1}
	b := control.VolumeArchiveBinding{Schema: 1, ID: "daily", Scope: scope, Admin: admin.Public()}
	b.Source.Owner.Node, b.Source.Owner.Key = "n1", id.Public
	m := volumearchive.Manifest{Schema: 2, ID: "daily", Scope: scope, Binding: b.Digest()}
	var out bytes.Buffer
	w, key, err := clusterbackup.WriteSealedKey(&out, [][32]byte{admin.Public()}, clusterbackup.SealedTo{Cluster: scope.Cluster, Context: m.ContextOf()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = w.Write(bytes.Repeat([]byte("package data "), 100)); err != nil {
		t.Fatal(err)
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err = os.WriteFile(filepath.Join(dir, archiveDataName), out.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	m.DataBytes = uint64(out.Len())
	seal, err := nodeseal.NewKey(id.Private.Seed())
	if err != nil {
		t.Fatal(err)
	}
	r := &Runtime{Identity: id, reports: db}
	return rekeyNode{r: r, store: &archiveStore{dir: root}, j: control.VolumeArchive{Phase: "Restoring", Binding: b, Manifest: &m}, key: key, seal: seal}
}

func (n rekeyNode) put(t *testing.T, key []byte, sealTo [32]byte) archiveKeyReply {
	t.Helper()
	box, err := nodeseal.SealTo(control.ArchiveKeyTransit(n.j.Binding), n.j.Binding.Admin, sealTo, key)
	if err != nil {
		t.Fatal(err)
	}
	return n.r.storeArchiveKey(context.Background(), cluster.View{}, n.r, n.store, n.j, archiveKeyRequest{Op: archiveKeyPut, SealKey: sealTo, Box: box})
}

// The owner keeps a data key only when it opens the package: the right key is
// stored (and then opens), a key of another package, a box sealed to another
// seal key and a package of the wrong size are refused with fixed codes and
// nothing is kept.
func TestOwnerKeepsOnlyAKeyThatOpensThePackage(t *testing.T) {
	n := newRekeyNode(t)
	st := nodeseal.BoltStore{DB: n.r.reports}
	has := func() bool { _, ok := findArchiveKey(st, n.j.Binding); return ok }

	if got := n.put(t, bytes.Repeat([]byte{3}, 32), n.seal.Public()); got.Refusal != "ARCHIVE_KEY_MISMATCH" || has() {
		t.Fatal("a key of another package was kept", got.Refusal)
	}
	other, _ := nodeseal.NewKey(bytes.Repeat([]byte{9}, 32))
	if got := n.put(t, n.key, other.Public()); got.Refusal != "ARCHIVE_KEY_SEAL_CHANGED" || has() {
		t.Fatal("a box sealed to another seal key was kept", got.Refusal)
	}
	short := n.j
	m := *short.Manifest
	m.DataBytes++
	short.Manifest = &m
	box, _ := nodeseal.SealTo(control.ArchiveKeyTransit(n.j.Binding), n.j.Binding.Admin, n.seal.Public(), n.key)
	if got := n.r.storeArchiveKey(context.Background(), cluster.View{}, n.r, n.store, short, archiveKeyRequest{Op: archiveKeyPut, SealKey: n.seal.Public(), Box: box}); got.Refusal != "ARCHIVE_KEY_NO_PACKAGE" || has() {
		t.Fatal("a package of the wrong size was accepted", got.Refusal)
	}
	got := n.put(t, n.key, n.seal.Public())
	if got.Refusal != "" || got.Fingerprint == "" || !has() {
		t.Fatal("the right key was refused", got.Refusal)
	}
	opened, err := openArchiveKey(&nodeseal.Node{Self: n.r.Identity.Public, Key: n.seal, Store: st}, st, n.j.Binding)
	if err != nil || !bytes.Equal(opened, n.key) {
		t.Fatal("the kept key does not open", err)
	}
	if again := n.put(t, n.key, n.seal.Public()); again.Refusal != "" || again.Fingerprint != got.Fingerprint {
		t.Fatal("a second put must be the same answer")
	}
}

// Only a current voter may ask a node for an archive's key: a key that is not
// in the member directory, or is a learner, is refused.
func TestArchiveKeyAskerMustBeAVoter(t *testing.T) {
	if archiveKeyAsker(control.Policy{}, cluster.View{}, [32]byte{1}) {
		t.Fatal("a node was taken as a voter with no committed state")
	}
}
