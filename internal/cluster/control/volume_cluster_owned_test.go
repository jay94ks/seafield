// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

// A cluster-owned registry Volume has no tenant. It is created through the
// same create-volume path, authorised by ManageCluster, and never moves.
func TestClusterOwnedRegistryVolume(t *testing.T) {
	f := newBackupCore(t)
	scope := volumes.Scope{Cluster: f.p.Cluster, Registry: "builtin", ID: "data", Generation: 1}
	if !scope.ClusterOwned() || scope.Key() != "@cluster/@registry/builtin/data" {
		t.Fatal(scope.Key())
	}

	plain := f.session
	plain.ID = "plain"
	plain.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read, access.ManageVolumes}}}
	plain.Signature = ed25519.Sign(f.node, access.SessionBytes(plain))
	full := f.session
	f.session = plain
	f.apply("tenant-scope-only", "create-volume", 0, volumeFact(t, scope, "node-a", f.node), state.Forbidden)
	f.session = full

	f.apply("cluster-registry", "create-volume", 0, volumeFact(t, scope, "node-a", f.node), state.Applied)
	v, ok := f.view().Volume(scope)
	if !ok || !v.Scope().ClusterOwned() {
		t.Fatal("cluster-owned volume missing")
	}
	c, err := f.p.Catalog(f.s)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.Prepare(c, "admin", v.Revision(), 1, "move", volumes.Owner{Node: "node-b", Key: [32]byte{9}, Native: "n"}, [32]byte{1}, 1); !errors.Is(err, volumes.ErrNotMovable) {
		t.Fatal(err)
	}
}

// The queued create path takes a cluster registry scope like a tenant one;
// only the cluster ("") node quota and limits apply.
func TestClusterOwnedRegistryVolumeQueuedCreate(t *testing.T) {
	f, q := createCore(t)
	q.Scope = volumes.Scope{Cluster: f.p.Cluster, Registry: "builtin", ID: "data", Generation: 1}
	f.apply("reserve-cluster", "begin-volume-create", 0, q, state.Applied)
	view, ok := f.view().Creation(q.Scope)
	if !ok || view.Phase != "Reserved" {
		t.Fatal("cluster creation", ok, view.Phase)
	}
	c, err := f.p.Catalog(f.s)
	if err != nil {
		t.Fatal(err)
	}
	rows, _, err := f.view().Page(c, "admin", "", "")
	if err != nil || len(rows) == 0 {
		t.Fatal("cluster rows", rows, err)
	}
	found := false
	for _, r := range rows {
		found = found || r.Scope == q.Scope
	}
	if !found {
		t.Fatal("cluster creation missing from the tenant-less page")
	}
	commitCreation(t, f, VolumeCreateReport{Scope: q.Scope, Revision: 1, Prepared: true}, state.Applied)
	ready := restoreReady(t, f, view.Spec)
	commitCreation(t, f, VolumeCreateReport{Scope: q.Scope, Revision: 2, Ready: &ready}, state.Applied)
	if v, ok := f.view().Volume(q.Scope); !ok || !v.Scope().ClusterOwned() {
		t.Fatal("cluster registry Volume not published")
	}
}
