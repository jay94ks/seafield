// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/registry"
	"github.com/jay94ks/seafield/internal/workload"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

func registryAdoption(t *testing.T, f *backupCoreFixture, spec registry.Specification) exportbundle.Adoption {
	t.Helper()
	data, err := json.Marshal(RegistryAdoptionData{Type: "hosted", Spec: spec})
	if err != nil {
		t.Fatal(err)
	}
	a := exportbundle.Adoption{Kind: "registries", OldID: "hosted/" + spec.Tenant + "/" + spec.ID, OldRevision: 3, BundleID: "bundle-1", Data: data}
	a.Digest = exportbundle.AdoptionDigest(a)
	if _, err := hex.DecodeString(a.Digest); err != nil {
		t.Fatal(err)
	}
	return a
}

// adopt-registry registers a hosted registry stopped over its adopted data
// volume, with the signed adopt operation as its original; the ordinary
// start-registry then serves it, and refusals name what is missing.
func TestAdoptRegistry(t *testing.T) { testAdoptRegistry(t, "node-a") }

func TestAdoptRegistryOnAServerWhoseIDStartsWithADigit(t *testing.T) {
	testAdoptRegistry(t, "96625ba449bf6094")
}

func testAdoptRegistry(t *testing.T, node string) {
	t.Helper()
	f, _ := createCoreOn(t, node)
	// The bundle names the server by the id the old cluster knew it by.
	f.apply("n-a", AdoptNodeAction, 0, oldNodeAdoption(t, "node-a", oldNodeA), state.Applied)
	f.session.Scopes[0].Actions = append(f.session.Scopes[0].Actions, access.ManageRegistry)
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	// The old cluster and generation in the exported specification are
	// replaced: adopt writes this cluster and the adopted volume's generation.
	old := volumes.Scope{Cluster: [32]byte{77}, Tenant: "tenant", ID: "data", Generation: 9, Registry: "private"}
	spec := registry.Specification{Schema: 1, Tenant: "tenant", ID: "private", Node: oldNodeA, Address: "0.0.0.0:5443", Authority: "registry.example.test:5443", Volume: old, Enabled: true, Metadata: registry.MetadataLimits{ManifestBytes: 4096, Records: 64, TotalBytes: 1 << 20}, Blobs: registry.BlobLimits{BlobBytes: 1 << 20, TotalBytes: 8 << 20, Records: 64}, Budget: workload.Resources{CPU: 2, Memory: 16 << 20}, MaxRequests: 4, MaxHeaderBytes: 8192, RequestTimeoutMS: 30000, TokenSeconds: 60}
	a := registryAdoption(t, f, spec)
	refused := func(name string, a exportbundle.Adoption, want string) {
		t.Helper()
		_, r := f.try("admin", AdoptRegistryAction, 0, a)
		if r.Code != state.NotMet || !strings.Contains(r.Reason, want) {
			t.Fatalf("%s: code %v reason %q (want %q)", name, r.Code, r.Reason, want)
		}
	}
	refused("no volume yet", a, "data volume of hosted/tenant/private is not adopted yet")
	wrong := a
	wrong.OldID = "hosted/tenant/other"
	wrong.Digest = exportbundle.AdoptionDigest(wrong)
	if _, r := f.try("admin", AdoptRegistryAction, 0, wrong); r.Code == state.Applied {
		t.Fatal("an item whose old ID does not name its registry applied")
	}

	vd := VolumeAdoptionData{Tenant: "tenant", ID: "data", Registry: "private", Node: "node-a", Native: "sfc-volume-reg", Owner: "oldcluster/oldkey", UID: 10001, GID: 10001, Mode: 0750}
	va := volumeAdoption(t, f, vd, nil)
	f.apply("adopt-volume", AdoptVolumeAction, 0, va, state.Applied)
	refused("volume still being adopted", a, "still being adopted")
	job, ok := f.view().Creation(volumes.Scope{Cluster: f.p.Cluster, Tenant: "tenant", ID: "data", Generation: 1, Registry: "private"})
	if !ok {
		t.Fatal("the volume adoption left no creation")
	}
	commitCreation(t, f, VolumeCreateReport{Scope: job.Spec.Scope, Revision: 1, Prepared: true}, state.Applied)
	ready := restoreReady(t, f, job.Spec)
	commitCreation(t, f, VolumeCreateReport{Scope: job.Spec.Scope, Revision: 2, Ready: &ready}, state.Applied)

	f.apply("adopt-registry", AdoptRegistryAction, 0, a, state.Applied)
	book, err := f.p.Registries(f.s)
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := book.Entry("tenant", "private")
	if !ok || entry.Spec.Enabled || entry.Spec.Volume.Cluster != f.p.Cluster || entry.Spec.Volume.Generation != 1 || entry.Adopted == nil || entry.Adopted.ExportDigest != a.Digest || entry.Adopted.OldRevision != 3 {
		t.Fatalf("the adopted registry: %+v", entry)
	}
	// The original names the old cluster's id; the entry keeps the adopted node's.
	if entry.Spec.Node != node || entry.Adopted.Node != node || node == oldNodeA {
		t.Fatalf("the registry is for the node %q (adopted %q), want %q rather than %q", entry.Spec.Node, entry.Adopted.Node, node, oldNodeA)
	}
	if entry.Initial.Change.Action != AdoptRegistryAction || entry.Definition.Change.Action != AdoptRegistryAction {
		t.Fatalf("the original is %q / %q", entry.Initial.Change.Action, entry.Definition.Change.Action)
	}
	if _, r := f.try("admin", AdoptRegistryAction, 0, a); r.Code != state.NotMet || !strings.Contains(r.Reason, "already adopted") {
		t.Fatalf("the same export again: %v %q", r.Code, r.Reason)
	}
	items, err := f.p.Adopted(f.s, "registries")
	if err != nil || len(items) != 1 || items[a.OldID] != (AdoptedItem{Digest: a.Digest, NewID: "tenant/private"}) {
		t.Fatalf("adopted registries: %v %v", items, err)
	}

	// The entry, its signed original included, survives a snapshot round trip
	// and the registries still load.
	encoded, err := state.Encode(f.s)
	if err != nil {
		t.Fatal(err)
	}
	if f.s, err = state.Decode(encoded); err != nil {
		t.Fatal(err)
	}
	if _, err := f.p.Registries(f.s); err != nil {
		t.Fatalf("the adopted registry does not load: %v", err)
	}
	// The ordinary start enables it; the adoption stays on the entry.
	f.apply("start", "start-registry", 1, RegistrySelection{"tenant", "private"}, state.Applied)
	book, _ = f.p.Registries(f.s)
	if entry, _ = book.Entry("tenant", "private"); !entry.Spec.Enabled || entry.Adopted == nil {
		t.Fatalf("after start: %+v", entry)
	}
}

// The permission is looked at before anything else about the item is told:
// whoever may not manage volumes and registries of the tenant is refused as
// forbidden whatever the bundle names (a node nothing was re-registered for, a
// resource that exists). A user who may, but not on the node adopted for the
// name the bundle gives, is refused as forbidden by the reduction.
func TestAdoptVolumeAndRegistryAreForbiddenBeforeAnyOtherAnswer(t *testing.T) {
	f, _ := createCoreOn(t, "node-a")
	joinTestNodeB(t, f)
	f.apply("n-a", AdoptNodeAction, 0, oldNodeAdoption(t, "node-a", oldNodeA), state.Applied)
	f.apply("n-b", AdoptNodeAction, 0, oldNodeAdoption(t, "node-b", oldNodeB), state.Applied)

	forbidden := func(what string, action string, a any) {
		t.Helper()
		if _, r := f.try("admin", action, 0, a); r.Code != state.Forbidden {
			t.Fatalf("%s: code %v reason %q, want forbidden", what, r.Code, r.Reason)
		}
	}
	old := volumes.Scope{Cluster: [32]byte{77}, Tenant: "tenant", ID: "data", Generation: 9, Registry: "private"}
	registryOn := func(node string) exportbundle.Adoption {
		spec := registry.Specification{Schema: 1, Tenant: "tenant", ID: "private", Node: node, Address: "0.0.0.0:5443", Authority: "registry.example.test:5443", Volume: old, Enabled: true, Metadata: registry.MetadataLimits{ManifestBytes: 4096, Records: 64, TotalBytes: 1 << 20}, Blobs: registry.BlobLimits{BlobBytes: 1 << 20, TotalBytes: 8 << 20, Records: 64}, Budget: workload.Resources{CPU: 2, Memory: 16 << 20}, MaxRequests: 4, MaxHeaderBytes: 8192, RequestTimeoutMS: 30000, TokenSeconds: 60}
		return registryAdoption(t, f, spec)
	}
	volumeOn := func(node string) VolumeAdopt {
		return volumeAdoption(t, f, VolumeAdoptionData{Tenant: "tenant", ID: "data", Registry: "private", Node: node, Native: "sfc-volume-reg", Owner: "oldcluster/oldkey", UID: 10001, GID: 10001, Mode: 0750}, nil)
	}

	// Rights over the tenant, but the tenant is not allowed on node-b.
	f.session.Scopes[0].Actions = append(f.session.Scopes[0].Actions, access.ManageRegistry, access.ManageVolumes)
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	forbidden("a node the tenant is not allowed on (registry)", AdoptRegistryAction, registryOn(oldNodeB))
	forbidden("a node the tenant is not allowed on (volume)", AdoptVolumeAction, volumeOn("node-b"))

	// No rights over the tenant at all: forbidden, whichever node or item.
	f.session.Scopes[0].Actions = []access.Action{access.Read}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	forbidden("no rights, an adopted node (registry)", AdoptRegistryAction, registryOn(oldNodeA))
	forbidden("no rights, a node nothing was re-registered for (registry)", AdoptRegistryAction, registryOn("00000000000000f9"))
	forbidden("no rights, an adopted node (volume)", AdoptVolumeAction, volumeOn("node-a"))
	forbidden("no rights, a name nothing was re-registered for (volume)", AdoptVolumeAction, volumeOn("node-z"))
}
