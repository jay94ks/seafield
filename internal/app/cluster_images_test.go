// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/nodestorage"
	"github.com/jay94ks/seafield/internal/registry"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

// The node makes its store under the default root, signs a Ready the
// volume book accepts, finds the same directory after a crash, and opens it
// as the shared store only while it is the directory it signed.
func TestClusterImagesStorePreparesAndOpens(t *testing.T) {
	ctx := context.Background()
	private := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{5}, 32))
	public := [32]byte(private.Public().(ed25519.PublicKey))
	cluster := [32]byte{3}
	root := nodestorage.Root{Definition: nodestorage.Definition{Node: "node-a", Key: public, ID: nodestorage.DefaultRootID, Path: t.TempDir()}, Generation: 1, Revision: 1}
	handle, err := nodestorage.OpenDirectory(root.Definition.Path)
	if errors.Is(err, nodestorage.ErrUnsupported) {
		t.Skip("host lacks required native ext4 identity")
	}
	if err != nil {
		t.Fatal(err)
	}
	_ = handle.Close()
	roots, err := nodestorage.OpenRoots(filepath.Join(t.TempDir(), "roots.db"), cluster, "node-a", private)
	if err != nil {
		t.Fatal(err)
	}
	defer roots.Close()
	if err = roots.Desired(root); err != nil {
		t.Fatal(err)
	}
	if err = roots.Step(ctx, nodestorage.RootNativeKey(root.Reference(cluster))); err != nil {
		t.Fatal(err)
	}
	fact, err := roots.Fact(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	root.Attestation = &fact
	r := &Runtime{ctx: ctx, Identity: &identity.Identity{Private: private, Public: public}, controlPolicy: control.Policy{Cluster: cluster}, nodeRoots: roots}
	scope := volumes.Scope{Cluster: cluster, Images: "node-a", ID: clusterImagesID, Generation: 1}

	ready, err := r.prepareClusterImages(ctx, root, scope)
	if err != nil {
		t.Fatal(err)
	}
	if ready.Spec != volumes.ClusterImagesSpec(scope, public) || ready.Fixed.Path != volumes.ClusterImagesPath(root.Definition.Path, scope) {
		t.Fatal("ready", ready.Fixed.Path)
	}
	if _, err = volumes.NewClusterImages(ready); err != nil {
		t.Fatal("book refuses the ready", err)
	}
	// After a crash before the report: the recorded pin, the same directory.
	again, err := r.prepareClusterImages(ctx, root, scope)
	if err != nil || !again.Fixed.Directory.MatchesOriginal(ready.Fixed.Directory) {
		t.Fatal("repeat", err)
	}
	if _, held, err := roots.RecordedPin(root.Reference(cluster), clusterImagesConsumer(scope)); err != nil || !held {
		t.Fatal("root pin", held, err)
	}

	store := control.ClusterImagesStore{Scope: scope, Native: ready}
	if err = r.openClusterImages(store); err != nil {
		t.Fatal(err)
	}
	if r.sharedImages() == nil {
		t.Fatal("not open")
	}
	if err = r.openClusterImages(store); err != nil {
		t.Fatal("open twice", err)
	}
	other := store
	other.Scope.ID = "other"
	if err = r.openClusterImages(other); err == nil {
		t.Fatal("a second store opened")
	}
	if err = r.closeClusterImages(); err != nil || r.sharedImages() != nil {
		t.Fatal("close", err)
	}

	// A directory replaced behind the node's back is not the one it signed.
	if err = os.RemoveAll(ready.Fixed.Path); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(ready.Fixed.Path, 0700); err != nil {
		t.Fatal(err)
	}
	if err = r.openClusterImages(store); err == nil {
		t.Fatal("opened a replaced directory")
	}
}

func TestRegistrySharedCheckReadsTheStoreDirectory(t *testing.T) {
	scope := volumes.Scope{Cluster: [32]byte{1}, Tenant: "t", Registry: "r", ID: "data", Generation: 1}
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	// A Volume the registry never opened passes.
	if err = volumes.CheckSharedRoot(scope, root); err != nil {
		t.Fatal(err)
	}
	// A store directory whose database is not a regular file fails closed.
	if err = os.MkdirAll(filepath.Join(dir, "registry", "registry.db"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = volumes.CheckSharedRoot(scope, root); !errors.Is(err, volumes.ErrSharedBlobs) {
		t.Fatal("broken store passed", err)
	}
	// Other scopes are not checked.
	if err = volumes.CheckSharedRoot(volumes.Scope{Cluster: [32]byte{1}, Tenant: "t", App: "a", ID: "data", Generation: 1}, root); err != nil {
		t.Fatal(err)
	}
}

func TestClusterImagesPageTotalsAndPaging(t *testing.T) {
	digest := func(i int) string { return fmt.Sprintf("sha256:%064x", i) }
	var all []registry.SharedBlobView
	for i := 1; i <= control.ClusterImagesPageSize+2; i++ {
		v := registry.SharedBlobView{Digest: digest(i), Size: 10, Refs: []string{"a/r", "b/r"}}
		if i == 2 {
			v.Refs, v.Unreferenced = nil, 1000
		}
		all = append(all, v)
	}
	q := control.ClusterImagesQuery{Node: "node-a"}
	base := control.ClusterImagesPage{Schema: 1, Node: "node-a", Code: "ok", Blobs: []control.ClusterImagesBlob{}}
	first := clusterImagesPage(base, all, "")
	if !first.Valid(q) || len(first.Blobs) != control.ClusterImagesPageSize || first.Next != digest(control.ClusterImagesPageSize) {
		t.Fatal("first page", len(first.Blobs), first.Next, first.Valid(q))
	}
	if first.Count != len(all) || first.Unreferenced != 1 || first.StoredBytes != int64(10*len(all)) || first.SavedBytes != int64(10*(len(all)-1)) {
		t.Fatal("totals", first.Count, first.Unreferenced, first.StoredBytes, first.SavedBytes)
	}
	if b := first.Blobs[1]; b.Refs != 0 || b.Unreferenced != 1000 || b.DiscardAt != 1000+registry.DiscardGrace.Milliseconds() {
		t.Fatal("unreferenced row", b)
	}
	q.After = first.Next
	second := clusterImagesPage(base, all, q.After)
	if !second.Valid(q) || len(second.Blobs) != 2 || second.Next != "" {
		t.Fatal("second page", len(second.Blobs), second.Next)
	}
	// A page that claims a referenced blob is waiting for discard is refused.
	bad := second
	bad.Blobs = append([]control.ClusterImagesBlob{}, second.Blobs...)
	bad.Blobs[0].DiscardAt = 5
	if bad.Valid(q) {
		t.Fatal("inconsistent row accepted")
	}
}

// After a committed refusal of its "ready" report the node does not prepare
// or resend it while the books the reducer reads are unchanged: every resend
// was a Raft entry. A change to them lets it try again.
func TestClusterImagesRefusalWaitsForChange(t *testing.T) {
	s, err := state.New("admin")
	if err != nil {
		t.Fatal(err)
	}
	fact := nodestorage.RootFact{}
	root := nodestorage.Root{Definition: nodestorage.Definition{Node: "node-a", ID: nodestorage.DefaultRootID}, Attestation: &fact}
	// The runtime has no node roots, so reaching prepareClusterImages panics;
	// that is how the test sees an attempt.
	r := &Runtime{controlPolicy: control.Policy{Cluster: [32]byte{3}}}
	attempts := func() (tried bool) {
		defer func() { tried = recover() != nil }()
		_ = r.createClusterImages(context.Background(), cluster.View{State: s}, root, "node-a")
		return false
	}
	if !attempts() {
		t.Fatal("no attempt without a refusal")
	}
	gate := clusterImagesGateOf(s)
	r.images.refused = &gate
	if attempts() {
		t.Fatal("refused report prepared again on the same books")
	}
	moved := gate
	moved.volumes++
	r.images.refused = &moved
	if !attempts() {
		t.Fatal("report not retried after the books changed")
	}
}
