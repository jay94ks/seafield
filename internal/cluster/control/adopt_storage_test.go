// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/exportbundle"
)

func storageAdoption(t *testing.T, d StorageAdoption, rev uint64) exportbundle.Adoption {
	t.Helper()
	data, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	a := exportbundle.Adoption{Kind: "storage", OldID: d.Node + "/" + d.ID, OldRevision: rev, BundleID: "bundle-1", Data: data}
	a.Digest = exportbundle.AdoptionDigest(a)
	return a
}

// adopt-storage registers a node's storage root with its policy and provenance,
// leaves the attestation to the node, says "already" for the same export, and
// refuses by name: a tenant not adopted yet, a root that exists, a node that
// is not in the cluster.
func TestAdoptStorage(t *testing.T) {
	f := newNodeStorageFixture(t)
	adoptNodeA(t, f)
	d := StorageAdoption{Node: "node-a", ID: "data", Path: "/srv/sfc-data", Tenants: []string{"tenant"}, CapacityBytes: 1 << 30, ArchiveDefault: true}
	a := storageAdoption(t, d, 9)
	f.apply("admin", AdoptStorageAction, 0, a, state.Applied)
	roots, err := f.p.NodeStorage(f.s)
	if err != nil {
		t.Fatal(err)
	}
	root, ok := roots.Root("node-a", "data")
	if !ok || root.Definition.Path != "/srv/sfc-data" || root.Definition.CapacityBytes != 1<<30 || !root.ArchiveDefault || root.Attestation != nil ||
		root.Adopted == nil || root.Adopted.ExportDigest != a.Digest || root.Adopted.OldID != "node-a/data" || root.Adopted.OldRevision != 9 {
		t.Fatalf("adopted root: %+v", root)
	}
	items, err := f.p.Adopted(f.s, "storage")
	if err != nil || len(items) != 1 || items["node-a/data"] != (AdoptedItem{Digest: a.Digest, NewID: "node-a/data"}) {
		t.Fatalf("adopted storage: %v %v", items, err)
	}
	if _, r := f.try("admin", AdoptStorageAction, 0, a); r.Code != state.NotMet || !strings.Contains(r.Reason, "already adopted") {
		t.Fatalf("the same export again: %v %q", r.Code, r.Reason)
	}
	other := d
	other.CapacityBytes = 2 << 30
	if _, r := f.try("admin", AdoptStorageAction, 0, storageAdoption(t, other, 9)); r.Code != state.NotMet || !strings.Contains(r.Reason, "already exists") {
		t.Fatalf("other content under the ID: %v %q", r.Code, r.Reason)
	}
	missing := StorageAdoption{Node: "node-a", ID: "more", Path: "/srv/more", Tenants: []string{"ghost"}}
	if _, r := f.try("admin", AdoptStorageAction, 0, storageAdoption(t, missing, 1)); r.Code != state.NotMet || !strings.Contains(r.Reason, "tenant ghost") {
		t.Fatalf("a tenant not adopted: %v %q", r.Code, r.Reason)
	}
	away := StorageAdoption{Node: "node-z", ID: "x", Path: "/srv/x", AllTenants: true}
	if _, r := f.try("admin", AdoptStorageAction, 0, storageAdoption(t, away, 1)); r.Code != state.NotMet || !strings.Contains(r.Reason, "node node-z") {
		t.Fatalf("a node not in the cluster: %v %q", r.Code, r.Reason)
	}
	if _, r := f.try("manager", AdoptStorageAction, 0, storageAdoption(t, missing, 1)); r.Code == state.Applied {
		t.Fatal("a non-admin adopted storage")
	}
}
