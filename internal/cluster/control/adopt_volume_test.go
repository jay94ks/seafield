// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"golang.org/x/sys/unix"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	// The old cluster is stopped on the node, unless a test says otherwise.
	const root = "/var/lib/sfc"
	st := adopt.Check{Kind: adopt.KindOldClusterStop, Subject: root, Cluster: f.p.Cluster, Expect: adopt.StoppedValue(root), Observed: adopt.StoppedValue(root), At: 2, ExportDigest: c.ExportDigest}
	stopped := adopt.Sign(st, f.node, node)
	return VolumeAdopt{Adoption: a, Check: adopt.Sign(c, f.node, node), Stopped: &stopped}
}

// adopt-volume runs the ordinary creation pipeline with the signed adopt
// operation as its original and the owner node's check as evidence: the node
// finds the engine volume under its old name, the registered volume keeps the
// adoption, and a refusal names what failed in fixed words.
func TestAdoptVolume(t *testing.T) {
	f, q := createCore(t)
	f.apply("n-a", AdoptNodeAction, 0, oldNodeAdoption(t, "node-a", oldNodeA), state.Applied)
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

// A volume is adopted only with the owner node's proof that the old cluster is
// stopped there: signed by that node, for this cluster and this export item,
// about an absolute clean state root the importer named, from the time of the
// adoption, with the verdict ok. A running old cluster is refused with its
// reason, and so is an adoption without any proof (the exported item cannot
// say where the old cluster lives, so nothing is "skipped").
func TestAdoptVolumeNeedsTheOldClusterStopped(t *testing.T) {
	f, q := createCore(t)
	f.apply("n-a", AdoptNodeAction, 0, oldNodeAdoption(t, "node-a", oldNodeA), state.Applied)
	d := VolumeAdoptionData{Tenant: "tenant", App: "app", ID: "created", Node: "node-a", Native: "sfc-volume-old", Owner: "oldcluster/oldkey", UID: 10001, GID: 10001, Mode: 0750}
	const oldRoot = "/var/lib/sfc-old"
	node := [32]byte(f.node.Public().(ed25519.PublicKey))
	with := func(mutate func(*adopt.Check)) VolumeAdopt {
		a := volumeAdoption(t, f, d, nil)
		raw, _ := hex.DecodeString(a.Adoption.Digest)
		c := adopt.Check{Kind: adopt.KindOldClusterStop, Subject: oldRoot, Cluster: f.p.Cluster, Expect: adopt.StoppedValue(oldRoot), Observed: adopt.StoppedValue(oldRoot), At: 2}
		copy(c.ExportDigest[:], raw)
		if mutate != nil {
			mutate(&c)
		}
		s := adopt.Sign(c, f.node, node)
		a.Stopped = &s
		return a
	}
	refused := func(name string, a VolumeAdopt, want string) {
		t.Helper()
		_, r := f.try("admin", AdoptVolumeAction, 0, a)
		if r.Code != state.NotMet || !strings.Contains(r.Reason, want) {
			t.Fatalf("%s: code %v reason %q (want %q)", name, r.Code, r.Reason, want)
		}
	}
	none := volumeAdoption(t, f, d, nil)
	none.Stopped = nil
	refused("no stop proof", none, "needs the node's proof")
	refused("a proof for another cluster", with(func(c *adopt.Check) { c.Cluster = [32]byte{1} }), "another cluster")
	refused("a proof whose expectation is for another root", with(func(c *adopt.Check) { c.Expect = adopt.StoppedValue("/var/lib/other") }), "another state root")
	refused("a relative state root", with(func(c *adopt.Check) {
		c.Subject, c.Expect, c.Observed = "var/lib/sfc", adopt.StoppedValue("var/lib/sfc"), adopt.StoppedValue("var/lib/sfc")
	}), "not usable")
	refused("an unclean state root", with(func(c *adopt.Check) {
		c.Subject, c.Expect, c.Observed = "/var/lib/../sfc", adopt.StoppedValue("/var/lib/../sfc"), adopt.StoppedValue("/var/lib/../sfc")
	}), "not usable")
	// The sockets the node probed are signed with the proof and bound into what
	// it expects: a proof that names sockets stands, and neither a different
	// list nor a list swapped after signing does.
	socks := []string{"/run/sfc/engine.sock", "/run/sfc/mgmt.sock"}
	withSockets := func(c *adopt.Check) {
		c.Sockets = socks
		c.Expect, c.Observed = adopt.StoppedValue(oldRoot, socks...), adopt.StoppedValue(oldRoot, socks...)
	}
	refused("sockets named but expectation for none", with(func(c *adopt.Check) { c.Sockets = socks }), "other sockets")
	refused("expectation for sockets the proof does not name", with(func(c *adopt.Check) {
		c.Expect, c.Observed = adopt.StoppedValue(oldRoot, socks...), adopt.StoppedValue(oldRoot, socks...)
	}), "other sockets")
	refused("too many sockets", with(func(c *adopt.Check) {
		many := make([]string, 9)
		for i := range many {
			many[i] = "/run/s" + string(rune('a'+i))
		}
		c.Sockets, c.Expect, c.Observed = many, adopt.StoppedValue(oldRoot, many...), adopt.StoppedValue(oldRoot, many...)
	}), "too many sockets")
	swapped := with(withSockets)
	swapped.Stopped.Sockets = []string{"/run/sfc/other.sock"} // not what the node signed
	refused("sockets swapped after signing", swapped, "does not verify")
	refused("a proof for another item", with(func(c *adopt.Check) { c.ExportDigest = [32]byte{7} }), "another export item")
	refused("a proof of another time", with(func(c *adopt.Check) { c.At = 5000 }), "not from the time")
	refused("a volume check in place of the proof", with(func(c *adopt.Check) { c.Kind = adopt.KindVolumeManaged }), "not an old-cluster-stopped")
	refused("the old cluster is running", with(func(c *adopt.Check) {
		c.Observed, c.Verdict, c.Reason = [32]byte{}, adopt.VerdictRefused, "running: pid 4242 holds /var/lib/sfc-old/node.lock"
	}), "not confirmed stopped: running")
	forged := with(nil)
	forged.Stopped.Node = [32]byte{9} // the signature no longer fits
	refused("a forged proof", forged, "does not verify")
	if _, ok := f.view().Creation(q.Scope); ok {
		t.Fatal("a refused adoption left a creation")
	}
	ok := with(nil)
	f.apply("adopt", AdoptVolumeAction, 0, ok, state.Applied)
	job, found := f.view().Creation(q.Scope)
	if !found || job.Adopted == nil || job.Adopted.Stopped == nil || job.Adopted.Stopped.Subject != oldRoot {
		t.Fatalf("the creation does not keep the stop proof: %+v", job)
	}
}

// The node half of the cutover rehearsal, with the real operating system and
// the real node proof: the old cluster's state root has a node.lock its daemon
// holds while it runs. The proof the node signs (adopt.ProveOldClusterStopped
// over adopt.OSProbe) is what the reducer reads, so a volume directory the
// old cluster left behind is refused while the old daemon still holds its
// lock, refused when the old root is the new daemon's own, and adopted once
// the old daemon has stopped. Nothing is created by a refused attempt.
func TestCutoverRehearsalAdoptsOnlyAfterTheOldClusterStops(t *testing.T) {
	f, q := createCore(t)
	f.apply("n-a", AdoptNodeAction, 0, oldNodeAdoption(t, "node-a", oldNodeA), state.Applied)
	d := VolumeAdoptionData{Tenant: "tenant", App: "app", ID: "created", Node: "node-a", Native: "sfc-volume-old", Owner: "oldcluster/oldkey", UID: 10001, GID: 10001, Mode: 0750}
	node := [32]byte(f.node.Public().(ed25519.PublicKey))
	oldRoot, newRoot := t.TempDir(), t.TempDir()
	lock := filepath.Join(oldRoot, "node.lock")
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// With the proof the node signs now, for this item.
	adoption := func(self adopt.Self) VolumeAdopt {
		a := volumeAdoption(t, f, d, nil)
		var digest [32]byte
		raw, _ := hex.DecodeString(a.Adoption.Digest)
		copy(digest[:], raw)
		s := adopt.ProveOldClusterStopped(adopt.OSProbe{}, adopt.Old{Root: oldRoot}, self, adopt.Binding{Cluster: f.p.Cluster, ExportDigest: digest}, time.Unix(2, 0), f.node, node)
		a.Stopped = &s
		return a
	}
	self := adopt.Self{Root: newRoot}
	refused := func(name string, a VolumeAdopt, want string) {
		t.Helper()
		_, r := f.try("admin", AdoptVolumeAction, 0, a)
		if r.Code != state.NotMet || !strings.Contains(r.Reason, want) {
			t.Fatalf("%s: code %v reason %q (want %q)", name, r.Code, r.Reason, want)
		}
		if _, ok := f.view().Creation(q.Scope); ok {
			t.Fatalf("%s: a refused adoption left a creation", name)
		}
	}

	// The old daemon is running: it holds its lock.
	held, err := os.Open(lock)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.Flock(int(held.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	refused("the old cluster still runs", adoption(self), "not confirmed stopped: running")

	// The old state is the new daemon's own root: it must be moved aside first.
	refused("the old root is the new root", adoption(adopt.Self{Root: oldRoot}), "not confirmed stopped: unsupported")

	// The old daemon stops and the same item is adopted.
	_ = held.Close()
	f.apply("adopt", AdoptVolumeAction, 0, adoption(self), state.Applied)
	job, found := f.view().Creation(q.Scope)
	if !found || job.Adopted == nil || job.Adopted.Stopped == nil || job.Adopted.Stopped.Verdict != adopt.VerdictOK {
		t.Fatalf("the creation does not keep the ok stop proof: %+v", job)
	}
}
