// SPDX-License-Identifier: Apache-2.0

package volumes

import (
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/nodestorage"
)

func TestClusterOwnedScopeShape(t *testing.T) {
	base := Scope{Cluster: [32]byte{1}, Registry: "builtin", ID: "data", Generation: 1}
	if !validScope(base) || !base.ClusterOwned() || base.Key() != "@cluster/@registry/builtin/data" {
		t.Fatal(base.Key())
	}
	for _, s := range []Scope{
		{Cluster: [32]byte{1}, ID: "data", Generation: 1},
		{Cluster: [32]byte{1}, App: "app", ID: "data", Generation: 1},
		{Cluster: [32]byte{1}, App: "app", Registry: "builtin", ID: "data", Generation: 1},
	} {
		if validScope(s) {
			t.Fatalf("tenantless scope %+v accepted", s)
		}
	}
}

func TestClusterImagesScopeShape(t *testing.T) {
	s := Scope{Cluster: [32]byte{1}, Images: "node-a", ID: "blobs", Generation: 1}
	if !validScope(s) || !s.ClusterImages() || s.Key() != "@cluster/@images/node-a/blobs" || ClusterImagesPath("/var/lib/sfc-storage", s) != "/var/lib/sfc-storage/.sfc-cluster-images/blobs-1" {
		t.Fatal(s.Key())
	}
	for _, bad := range []Scope{
		{Cluster: [32]byte{1}, Tenant: "t", Images: "node-a", ID: "blobs", Generation: 1},
		{Cluster: [32]byte{1}, Registry: "r", Images: "node-a", ID: "blobs", Generation: 1},
		{Cluster: [32]byte{1}, App: "a", Images: "node-a", ID: "blobs", Generation: 1},
		{Cluster: [32]byte{1}, Images: "Node", ID: "blobs", Generation: 1},
	} {
		if validScope(bad) {
			t.Fatalf("scope %+v accepted", bad)
		}
	}
	if authorizeScope(access.Catalog{}, "admin", s, "node-a") == nil {
		t.Fatal("a person may act on an image store")
	}
}

// The default storage root lists no tenants (AllTenants), and a fixed Volume
// registered on it must still open: the owner's root check once used the
// Tenants list and left such a registration in Creating forever.
func TestFixedRootUsableOnDefaultRoot(t *testing.T) {
	cluster, key := [32]byte{1}, [32]byte{2}
	def := nodestorage.DefaultDefinition("node-a", key, "/var/lib/sfc-storage")
	root := nodestorage.Root{Definition: def, Generation: 5, Attestation: &nodestorage.RootFact{Schema: 1}}
	ref := root.Reference(cluster)
	if !fixedRootUsable(root, cluster, ref, "vt") {
		t.Fatal("default (all tenants) root refused a tenant")
	}
	listed := root
	listed.Definition = nodestorage.Definition{Node: "node-a", Key: key, ID: "lab", Path: "/srv/lab", Tenants: []string{"vt"}}
	if !fixedRootUsable(listed, cluster, listed.Reference(cluster), "vt") || fixedRootUsable(listed, cluster, listed.Reference(cluster), "other") {
		t.Fatal("listed root policy changed")
	}
	closed := root
	closed.Draining = true
	if fixedRootUsable(closed, cluster, ref, "vt") {
		t.Fatal("draining root usable")
	}
	root.Attestation = nil
	if fixedRootUsable(root, cluster, ref, "vt") {
		t.Fatal("unattested root usable")
	}
}
