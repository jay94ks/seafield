// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/adopt"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

// fixedAdoption is the adopt-volume payload of a tenant's own directory: the
// node's fixed directory check of path under the root at rootPath, and its
// proof that the old cluster is stopped.
func fixedAdoption(t *testing.T, f *nodeStorageFixture, d VolumeAdoptionData, rootPath string, mutate func(*adopt.Check)) VolumeAdopt {
	t.Helper()
	data, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	scope := volumes.Scope{Tenant: d.Tenant, ID: d.ID}
	a := exportbundle.Adoption{Kind: "volumes", OldID: scope.Key(), OldRevision: 3, BundleID: "bundle-1", Data: data}
	a.Digest = exportbundle.AdoptionDigest(a)
	raw, _ := hex.DecodeString(a.Digest)
	node := [32]byte(f.node.Public().(ed25519.PublicKey))
	value := adopt.FixedValue(d.FixedRoot, rootPath, d.FixedPath)
	c := adopt.Check{Kind: adopt.KindVolumeFixed, Subject: d.FixedPath, Cluster: f.p.Cluster, Expect: value, Observed: value, At: 2}
	copy(c.ExportDigest[:], raw)
	if mutate != nil {
		mutate(&c)
	}
	const oldRoot = "/var/lib/sfc"
	st := adopt.Check{Kind: adopt.KindOldClusterStop, Subject: oldRoot, Cluster: f.p.Cluster, Expect: adopt.StoppedValue(oldRoot), Observed: adopt.StoppedValue(oldRoot), At: 2, ExportDigest: c.ExportDigest}
	stopped := adopt.Sign(st, f.node, node)
	return VolumeAdopt{Adoption: a, Check: adopt.Sign(c, f.node, node), Stopped: &stopped}
}

// A tenant's own directory is adopted against the storage root of the new
// cluster: the node's check says the directory is there, the creation keeps
// the adoption and never makes the directory, and a refusal names what failed.
func TestAdoptFixedVolume(t *testing.T) {
	f, q := fixedRegistrationFixture(t)
	adoptNodeA(t, f)
	d := VolumeAdoptionData{Tenant: "tenant", ID: "database", Node: "node-a", Native: "sfc-fixed-old", Fixed: true, FixedRoot: "hdd", FixedPath: "/mnt/hdd/database"}
	refused := func(name string, a VolumeAdopt, want string) {
		t.Helper()
		_, r := f.try("admin", AdoptVolumeAction, 0, a)
		if r.Code != state.NotMet || !strings.Contains(r.Reason, want) {
			t.Fatalf("%s: code %v reason %q (want %q)", name, r.Code, r.Reason, want)
		}
		if _, ok := mustVolumes(t, f).Creation(q.Scope); ok {
			t.Fatalf("%s: a refused adoption left a creation", name)
		}
	}
	gone := d
	gone.FixedRoot = "ssd"
	refused("a storage not adopted", fixedAdoption(t, f, gone, "/mnt/hdd", nil), "not adopted yet")
	refused("a check for another root path", fixedAdoption(t, f, d, "/mnt/other", nil), "another directory or storage root path")
	refused("a volume check in place of the directory check", fixedAdoption(t, f, d, "/mnt/hdd", func(c *adopt.Check) { c.Kind = adopt.KindVolumeManaged }), "not a fixed directory check")
	refused("a directory the node did not find", fixedAdoption(t, f, d, "/mnt/hdd", func(c *adopt.Check) {
		c.Observed, c.Verdict, c.Reason = [32]byte{}, adopt.VerdictRefused, "absent: there is no directory at /secret"
	}), "did not confirm the directory: absent")
	outside := d
	outside.FixedPath = "/mnt/elsewhere/database"
	refused("a directory outside the root", fixedAdoption(t, f, outside, "/mnt/hdd", nil), "not inside the storage root")
	noStop := fixedAdoption(t, f, d, "/mnt/hdd", nil)
	noStop.Stopped = nil
	refused("no stop proof", noStop, "old cluster is stopped")

	a := fixedAdoption(t, f, d, "/mnt/hdd", nil)
	f.apply("admin", AdoptVolumeAction, 0, a, state.Applied)
	job := f.creation(q.Scope)
	if job.Fixed == nil || job.Fixed.Path != d.FixedPath || job.Adopted == nil || job.Adopted.Native != d.Native || job.Spec.Kind != "node-fixed" {
		t.Fatalf("the creation does not carry the adoption: %+v", job)
	}
	if natives, err := f.p.AdoptedNatives(f.s); err != nil || len(natives) != 0 {
		t.Fatalf("a directory has no engine volume to map: %v %v", natives, err)
	}
	work, err := f.p.VolumeCreatePermit(f.s, f.p.TrustRoot, q.Scope)
	if err != nil || !work.Existing || work.Fixed == nil {
		t.Fatalf("the node must be told the directory exists: %+v %v", work, err)
	}
	encoded, err := state.Encode(f.s)
	if err != nil {
		t.Fatal(err)
	}
	if f.s, err = state.Decode(encoded); err != nil {
		t.Fatal(err)
	}
	f.creationReport(q.Scope, true, nil, nil, state.Applied)
	ready := f.fixedReady(q.Scope, 7)
	f.creationReport(q.Scope, false, &ready, nil, state.Applied)
	items, err := f.p.Adopted(f.s, "volumes")
	if err != nil || len(items) != 1 || items[a.Adoption.OldID] != (AdoptedItem{Digest: a.Adoption.Digest, NewID: q.Scope.Key()}) {
		t.Fatalf("adopted volumes: %v %v", items, err)
	}
	if _, r := f.try("admin", AdoptVolumeAction, 0, a); r.Code != state.NotMet || !strings.Contains(r.Reason, "already adopted") {
		t.Fatalf("the same export again: %v %q", r.Code, r.Reason)
	}
}

func mustVolumes(t *testing.T, f *nodeStorageFixture) Volumes {
	t.Helper()
	v, err := f.p.Volumes(f.s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}
