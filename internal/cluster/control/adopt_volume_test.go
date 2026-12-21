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

func volumeAdoption(t *testing.T, f *backupCoreFixture, d VolumeAdoptionData, mutate func(*adopt.Check)) VolumeAdopt {
	t.Helper()
	data, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	scope := volumes.Scope{Tenant: d.Tenant, App: d.App, ID: d.ID, Registry: d.Registry}
	a := exportbundle.Adoption{Kind: "volumes", OldID: scope.Key(), OldRevision: 4, BundleID: "bundle-1", Data: data}
	a.Digest = exportbundle.AdoptionDigest(a)
	raw, _ := hex.DecodeString(a.Digest)
	c := adopt.Check{Kind: adopt.KindVolumeManaged, Subject: d.Native, Cluster: f.p.Cluster, Expect: adopt.VolumeValue(d.Native, d.Owner), Observed: adopt.VolumeValue(d.Native, d.Owner), At: 2}
	copy(c.ExportDigest[:], raw)
	if mutate != nil {
		mutate(&c)
	}
	node := [32]byte(f.node.Public().(ed25519.PublicKey))
	return VolumeAdopt{Adoption: a, Check: adopt.Sign(c, f.node, node)}
}

// adopt-volume runs the ordinary creation pipeline with the signed adopt
// operation as its original and the owner node's check as evidence: the node
// finds the engine volume under its old name, the registered volume keeps the
// adoption, and a refusal names what failed in fixed words.
func TestAdoptVolume(t *testing.T) {
	f, q := createCore(t)
	d := VolumeAdoptionData{Tenant: "tenant", App: "app", ID: "created", Node: "node-a", Native: "sfc-volume-old", Owner: "oldcluster/oldkey", UID: 10001, GID: 10001, Mode: 0750}
	refused := func(name string, a VolumeAdopt, want string) {
		t.Helper()
		_, r := f.try("admin", AdoptVolumeAction, 0, a)
		if r.Code != state.NotMet || !strings.Contains(r.Reason, want) {
			t.Fatalf("%s: code %v reason %q (want %q)", name, r.Code, r.Reason, want)
		}
	}
	other := [32]byte{9}
	refused("a check for another cluster", volumeAdoption(t, f, d, func(c *adopt.Check) { c.Cluster = [32]byte{1} }), "another cluster")
	refused("a check for another engine volume", volumeAdoption(t, f, d, func(c *adopt.Check) {
		c.Subject, c.Expect, c.Observed = "sfc-volume-other", adopt.VolumeValue("sfc-volume-other", d.Owner), adopt.VolumeValue("sfc-volume-other", d.Owner)
	}), "another engine volume")
	refused("a check the node refused", volumeAdoption(t, f, d, func(c *adopt.Check) {
		c.Observed, c.Verdict, c.Reason = [32]byte{}, adopt.VerdictRefused, "absent: no such volume /srv/secret-path"
	}), "did not confirm the volume: absent")
	refused("a check of another time", volumeAdoption(t, f, d, func(c *adopt.Check) { c.At = 5000 }), "not from the time")
	missing := d
	missing.Tenant = "ghost"
	// An unknown tenant or a node the tenant is not placed on never reaches the
	// reducer: the operation's own authority check says no.
	denied := func(name string, a VolumeAdopt) {
		t.Helper()
		if _, r := f.try("admin", AdoptVolumeAction, 0, a); r.Code == state.Applied {
			t.Fatalf("%s: applied", name)
		}
	}
	denied("a tenant not adopted", volumeAdoption(t, f, missing, nil))
	elsewhere := d
	elsewhere.Node = "node-x"
	denied("a node the tenant is not on", volumeAdoption(t, f, elsewhere, nil))
	fixed := d
	fixed.Fixed = true
	refused("a fixed directory", volumeAdoption(t, f, fixed, nil), "fixed directory")
	forged := volumeAdoption(t, f, d, nil)
	forged.Check.Node = other // the signature no longer fits
	refused("a forged check", forged, "does not verify")
	if _, ok := f.view().Creation(q.Scope); ok {
		t.Fatal("a refused adoption left a creation")
	}

	a := volumeAdoption(t, f, d, nil)
	f.apply("adopt", AdoptVolumeAction, 0, a, state.Applied)
	job, ok := f.view().Creation(q.Scope)
	if !ok || job.Phase != "Reserved" || job.Adopted == nil || job.Adopted.Native != d.Native || job.Adopted.Owner != d.Owner || job.Adopted.OldRevision != 4 {
		t.Fatalf("the creation does not carry the adoption: %+v", job)
	}
	natives, err := f.p.AdoptedNatives(f.s)
	if err != nil || natives[volumes.NativeKey(job.Spec)] != (AdoptedNative{Native: d.Native, Owner: d.Owner}) || len(natives) != 1 {
		t.Fatalf("natives: %v %v", natives, err)
	}
	if _, r := f.try("admin", AdoptVolumeAction, 0, a); r.Code != state.NotMet || !strings.Contains(r.Reason, "already adopted") {
		t.Fatalf("the same export again: %v %q", r.Code, r.Reason)
	}
	// The pending creation survives a snapshot round trip, then the node's
	// ordinary reports finish it.
	encoded, err := state.Encode(f.s)
	if err != nil {
		t.Fatal(err)
	}
	if f.s, err = state.Decode(encoded); err != nil {
		t.Fatal(err)
	}
	commitCreation(t, f, VolumeCreateReport{Scope: q.Scope, Revision: 1, Prepared: true}, state.Applied)
	ready := restoreReady(t, f, job.Spec)
	commitCreation(t, f, VolumeCreateReport{Scope: q.Scope, Revision: 2, Ready: &ready}, state.Applied)
	if _, exists := f.view().Native("tenant", "app", "created"); !exists {
		t.Fatal("the adopted volume was not registered")
	}
	items, err := f.p.Adopted(f.s, "volumes")
	if err != nil || len(items) != 1 || items[a.Adoption.OldID] != (AdoptedItem{Digest: a.Adoption.Digest, NewID: q.Scope.Key()}) {
		t.Fatalf("adopted volumes: %v %v", items, err)
	}
	natives, err = f.p.AdoptedNatives(f.s)
	if err != nil || natives[volumes.NativeKey(job.Spec)].Native != d.Native {
		t.Fatalf("natives after registration: %v %v", natives, err)
	}
	if _, r := f.try("admin", AdoptVolumeAction, 0, a); r.Code != state.NotMet || !strings.Contains(r.Reason, "already adopted") {
		t.Fatalf("again after registration: %v %q", r.Code, r.Reason)
	}
}

// try is apply that returns the answer instead of requiring one.
func (f *backupCoreFixture) try(user, action string, expected uint64, payload any) (state.State, state.Result) {
	f.t.Helper()
	raw, err := ChangeBytes(action, user, expected, payload)
	if err != nil {
		f.t.Fatal(err)
	}
	var change Change
	_ = json.Unmarshal(raw, &change)
	op := UserOperation{Schema: 1, Session: f.session, At: 2, Epoch: f.s.ModuleEpoch(), RequestID: "try-" + action, RootRevision: f.s.Object(CommandKey(action)).Revision, Change: change}
	op.Signature = ed25519.Sign(f.admin, OperationBytes(op))
	cmd, err := op.SignedCommand()
	if err != nil {
		f.t.Fatal(err)
	}
	next, r, err := state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
	if err != nil {
		f.t.Fatal(err)
	}
	return next, r
}
