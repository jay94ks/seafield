// SPDX-License-Identifier: Apache-2.0

package volumes

import (
	"testing"

	"github.com/jay94ks/seafield/internal/access"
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
