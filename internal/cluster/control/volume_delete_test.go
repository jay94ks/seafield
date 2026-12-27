// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"github.com/jay94ks/seafield/internal/access"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

func TestVolumeDeleteAuthorityRetainsBackupAndRequiresExactNativeGone(t *testing.T) {
	f := newBackupCore(t)
	f.limits()
	f.begin("one", state.Applied)
	f.apply("busy-delete", "delete-volume", f.core().Revision(), f.scope, state.NotMet)
	f.commitReport(f.report("one", "ready"), state.Applied)
	f.apply("delete", "delete-volume", f.core().Revision(), f.scope, state.Applied)
	if !f.core().Deleting() || f.view().Quiescent() {
		t.Fatal("deletion not retained as pending work")
	}
	f.begin("after-delete", state.NotMet)
	owner := [32]byte(f.node.Public().(ed25519.PublicKey))
	work, err := f.p.VolumeDeletePermit(f.s, owner, f.scope)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.p.VolumeDeletePermit(f.s, [32]byte{1}, f.scope); err == nil {
		t.Fatal("foreign member obtained delete permit")
	}
	proof := volumes.NativeRemoved{Schema: 1, Scope: f.scope, Owner: work.Native.Owner, Key: volumes.NativeKey(work.Native.Spec), Generation: work.Native.Generation, DeleteRevision: work.Revision}
	for _, mutate := range []func(*volumes.NativeRemoved){
		func(p *volumes.NativeRemoved) { p.Key += "/other" },
		func(p *volumes.NativeRemoved) { p.Generation++ },
		func(p *volumes.NativeRemoved) { p.DeleteRevision++ },
	} {
		bad := proof
		mutate(&bad)
		bad.Signature = ed25519.Sign(f.node, volumes.NativeRemovedBytes(bad))
		raw, _ := json.Marshal(VolumeDeleteReport{Schema: 1, Operation: "delete", Epoch: 1, RootRevision: f.s.Object(VolumesKey).Revision, At: 2, Proof: bad})
		if _, err := f.p.ResolveVolumeDeleteReport(f.s, owner, raw); err == nil {
			t.Fatal("wrong original native accepted")
		}
	}
	proof.Signature = ed25519.Sign(f.node, volumes.NativeRemovedBytes(proof))
	raw, _ := json.Marshal(VolumeDeleteReport{Schema: 1, Operation: "delete", Epoch: 1, RootRevision: f.s.Object(VolumesKey).Revision, At: 2, Proof: proof})
	cmd, err := f.p.ResolveVolumeDeleteReport(f.s, owner, raw)
	if err != nil {
		t.Fatal(err)
	}
	next, result, err := state.ApplyAdmitted(f.s, f.s.Index()+1, cmd, f.p.Validate, f.p.Reduce, f.p.AdmitModule)
	if err != nil || result.Code != state.Applied {
		t.Fatal("native Gone not published", result, err)
	}
	f.s = next
	encoded, err := state.Encode(next)
	if err != nil {
		t.Fatal(err)
	}
	f.s, err = state.Decode(encoded)
	if err != nil || !f.core().Deleted() {
		t.Fatal("deleted tombstone lost after Snapshot", err)
	}
	if _, ok := f.view().Native("tenant", "app", "data"); ok {
		t.Fatal("deleted original exposed as usable native")
	}
	backup, ok := f.view().Backup(f.scope, "one")
	if !ok || backup.Phase != "Ready" || !f.view().Quiescent() {
		t.Fatal("independent backup erased or pending deletion lost")
	}
	_, replay, err := state.ApplyAdmitted(f.s, f.s.Index()+1, cmd, f.p.Validate, f.p.Reduce, f.p.AdmitModule)
	if err != nil || replay != result {
		t.Fatal("original Gone result changed", err)
	}
	// The name is taken again by a later generation, once every server can
	// read such a book; the old backup stays.
	// A book written without name reuse has neither field and loads as it is.
	raw, _, err = readCheckpoint(f.s, VolumesKey, f.p.Cluster, f.p.TrustRoot)
	if err != nil || bytes.Contains(raw, []byte(`"Retired"`)) || bytes.Contains(raw, []byte(`"NameReuse"`)) {
		t.Fatal("new fields written without name reuse", err)
	}
	q := VolumeCreate{Scope: f.scope, Node: "node-a", UID: 10001, GID: 10001, Mode: 0750, QuotaMode: "observe"}
	f.apply("same-generation", "begin-volume-create", 0, q, state.NotMet)
	q.Scope.Generation++
	f.apply("without-the-feature", "begin-volume-create", 0, q, state.NotMet)
	f.nameReuse = true
	f.apply("again", "begin-volume-create", 0, q, state.Applied)
	job, ok := f.view().Creation(q.Scope)
	if !ok {
		t.Fatal("no creation")
	}
	commitCreation(t, f, VolumeCreateReport{Scope: q.Scope, Revision: 1, Prepared: true}, state.Applied)
	ready := restoreReady(t, f, job.Spec)
	commitCreation(t, f, VolumeCreateReport{Scope: q.Scope, Revision: 2, Ready: &ready}, state.Applied)
	if _, ok := f.view().Native("tenant", "app", "data"); !ok {
		t.Fatal("the new volume is not usable")
	}
	if old, ok := f.view().Backup(f.scope, "one"); !ok || old.Phase != "Ready" {
		t.Fatal("the old volume's backup is gone")
	}
	encoded, err = state.Encode(f.s)
	if err == nil {
		f.s, err = state.Decode(encoded)
	}
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.p.Volumes(f.s); err != nil {
		t.Fatal("the book does not read", err)
	}
	// A second round with its own backup: both old rows stay while their
	// backups do, and each leaves with its last backup.
	for _, tenant := range []string{"", "tenant"} {
		f.apply("more-"+tenant, "set-volume-backup-limit", 1, VolumeBackupLimit{Tenant: tenant, Node: "node-a", Bytes: 1 << 20, Count: 4}, state.Applied)
	}
	first := f.scope
	f.scope = q.Scope
	f.begin("two", state.Applied)
	f.commitReport(f.report("two", "ready"), state.Applied)
	f.apply("delete-2", "delete-volume", f.core().Revision(), f.scope, state.Applied)
	deleteNative(t, f)
	second := f.scope
	q.Scope.Generation++
	// A cancelled creation over the deleted Volume leaves the book readable,
	// and the next generation takes the name.
	f.apply("cancelled", "begin-volume-create", 0, q, state.Applied)
	cancelled, _ := f.view().Creation(q.Scope)
	commitCreation(t, f, VolumeCreateReport{Scope: q.Scope, Revision: 1, Prepared: true}, state.Applied)
	prepared := restoreReady(t, f, cancelled.Spec)
	f.apply("cancel", "cancel-volume-create", 2, q.Scope, state.Applied)
	gone := volumes.NativeRemoved{Schema: 1, Scope: q.Scope, Owner: prepared.Owner, Key: volumes.NativeKey(cancelled.Spec), Generation: 1, DeleteRevision: 3}
	gone.Signature = ed25519.Sign(f.node, volumes.NativeRemovedBytes(gone))
	commitCreation(t, f, VolumeCreateReport{Scope: q.Scope, Revision: 3, Gone: &gone}, state.Applied)
	f.view()
	q.Scope.Generation++
	f.apply("third", "begin-volume-create", 0, q, state.Applied)
	job, ok = f.view().Creation(q.Scope)
	if !ok {
		t.Fatal("no third creation")
	}
	commitCreation(t, f, VolumeCreateReport{Scope: q.Scope, Revision: 1, Prepared: true}, state.Applied)
	ready = restoreReady(t, f, job.Spec)
	commitCreation(t, f, VolumeCreateReport{Scope: q.Scope, Revision: 2, Ready: &ready}, state.Applied)
	if n := len(f.view().retired); n != 2 {
		t.Fatal("retired rows", n)
	}
	for i, old := range []struct {
		scope volumes.Scope
		id    string
	}{{first, "one"}, {second, "two"}} {
		f.scope = old.scope
		job, ok := f.view().Backup(old.scope, old.id)
		if !ok {
			t.Fatal("backup", old.id)
		}
		f.apply("drop-"+old.id, "delete-volume-backup", job.Revision, VolumeBackupSelection{Scope: old.scope, ID: old.id}, state.Applied)
		f.commitReport(f.report(old.id, "gone"), state.Applied)
		if n := len(f.view().retired); n != 1-i {
			t.Fatal("retired rows after", old.id, n)
		}
		if _, ok := f.view().Backup(old.scope, old.id); ok {
			t.Fatal("record of a released volume left", old.id)
		}
	}
	raw, _, err = readCheckpoint(f.s, VolumesKey, f.p.Cluster, f.p.TrustRoot)
	if err != nil || bytes.Contains(raw, []byte(`"Retired"`)) {
		t.Fatal("empty retired list is written", err)
	}
}

// deleteNative publishes the node's proof that the current Volume is gone.
func deleteNative(t *testing.T, f *backupCoreFixture) {
	t.Helper()
	owner := [32]byte(f.node.Public().(ed25519.PublicKey))
	work, err := f.p.VolumeDeletePermit(f.s, owner, f.scope)
	if err != nil {
		t.Fatal(err)
	}
	proof := volumes.NativeRemoved{Schema: 1, Scope: f.scope, Owner: work.Native.Owner, Key: volumes.NativeKey(work.Native.Spec), Generation: work.Native.Generation, DeleteRevision: work.Revision}
	proof.Signature = ed25519.Sign(f.node, volumes.NativeRemovedBytes(proof))
	raw, _ := json.Marshal(VolumeDeleteReport{Schema: 1, Operation: "delete", Epoch: 1, RootRevision: f.s.Object(VolumesKey).Revision, At: 2, Proof: proof})
	cmd, err := f.p.ResolveVolumeDeleteReport(f.s, owner, raw)
	if err != nil {
		t.Fatal(err)
	}
	next, result, err := state.ApplyAdmitted(f.s, f.s.Index()+1, cmd, f.p.Validate, f.p.Reduce, f.p.AdmitModule)
	if err != nil || result.Code != state.Applied {
		t.Fatal("native Gone not published", result, err)
	}
	f.s = next
}

// A tenant whose deleted Volume's row is retired is deleted to the end: its
// backup blocks the deletion until it is deleted, and the row leaves with it.
func TestTenantRetirementWithARetiredVolumeRow(t *testing.T) {
	f := newBackupCore(t)
	f.limits()
	f.begin("one", state.Applied)
	f.commitReport(f.report("one", "ready"), state.Applied)
	first := f.scope
	f.apply("delete", "delete-volume", f.core().Revision(), f.scope, state.Applied)
	deleteNative(t, f)
	f.nameReuse = true
	q := VolumeCreate{Scope: f.scope, Node: "node-a", UID: 10001, GID: 10001, Mode: 0750, QuotaMode: "observe"}
	q.Scope.Generation++
	f.apply("again", "begin-volume-create", 0, q, state.Applied)
	job, _ := f.view().Creation(q.Scope)
	commitCreation(t, f, VolumeCreateReport{Scope: q.Scope, Revision: 1, Prepared: true}, state.Applied)
	ready := restoreReady(t, f, job.Spec)
	commitCreation(t, f, VolumeCreateReport{Scope: q.Scope, Revision: 2, Ready: &ready}, state.Applied)
	f.nameReuse = false
	if len(f.view().retired) != 1 {
		t.Fatal("no retired row")
	}
	selection := TenantRetirementSelection{Tenant: "tenant", Operation: "tenant-delete"}
	f.apply("retire-begin", "begin-tenant-retirement", tenantFixtureState(t, f).Revision, selection, state.Applied)
	f.scope = q.Scope
	f.apply("delete-2", "delete-volume", f.core().Revision(), f.scope, state.Applied)
	deleteNative(t, f)
	f.scope = first
	backup, _ := f.view().Backup(first, "one")
	f.apply("drop", "delete-volume-backup", backup.Revision, VolumeBackupSelection{Scope: first, ID: "one"}, state.Applied)
	f.commitReport(f.report("one", "gone"), state.Applied)
	if len(f.view().retired) != 0 {
		t.Fatal("the retired row stays without a backup")
	}
	report := tenantFixtureReport(t, f)
	raw, _ := json.Marshal(report)
	command, err := f.p.ResolveTenantRetirementReport(f.s, report.Proof.Owner, raw)
	if err != nil {
		t.Fatal(err)
	}
	next, result, err := state.ApplyAdmitted(f.s, f.s.Index()+1, command, f.p.Validate, f.p.Reduce, f.p.AdmitModule)
	if err != nil || result.Code != state.Applied {
		t.Fatal("owner closure", result, err)
	}
	f.s = next
	f.apply("retire-finish", "finish-tenant-retirement", tenantFixtureState(t, f).Revision, selection, state.Applied)
	if tenantFixtureState(t, f).Phase != access.TenantDeleted || len(f.view().retired) != 0 {
		t.Fatal("tenant not deleted to the end")
	}
}
