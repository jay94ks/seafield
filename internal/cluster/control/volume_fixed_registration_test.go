// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/nodestorage"
	"github.com/jay94ks/seafield/internal/refusal"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

// These tests use the PRODUCT FSM/Volume cores with simulated signed native
// inputs. They prove no filesystem, mount, Docker or Raft adapter success.
func fixedRegistrationFixture(t *testing.T) (*nodeStorageFixture, VolumeFixedRegister) {
	t.Helper()
	f := newNodeStorageFixture(t)
	f.apply("admin", "add-node-storage", 0, nodestorage.Definition{Node: "node-a", ID: "hdd", Path: "/mnt/hdd", Tenants: []string{"tenant"}}, state.Applied)
	f.observe()
	for _, tenant := range []string{"", "tenant"} {
		f.apply("admin", "set-node-quota", 0, tenancy.NodeLimit{Tenant: tenant, Node: "node-a", Owner: f.p.TrustRoot, Capacity: workload.Resources{CPU: 100, Memory: 1 << 20}, Networks: 1, MaxConsumers: 4}, state.Applied)
	}
	return f, VolumeFixedRegister{Scope: volumes.Scope{Cluster: f.p.Cluster, Tenant: "tenant", ID: "database", Generation: 1}, Node: "node-a", Storage: "hdd", RootGeneration: f.root().Generation, Path: "/mnt/hdd/database", QuotaMode: "observe"}
}

func (f *nodeStorageFixture) creation(scope volumes.Scope) VolumeCreation {
	f.t.Helper()
	v, err := f.p.Volumes(f.s)
	if err != nil {
		f.t.Fatal(err)
	}
	j, ok := v.Creation(scope)
	if !ok {
		f.t.Fatal("missing original creation")
	}
	return j
}

func (f *nodeStorageFixture) creationReport(scope volumes.Scope, prepared bool, ready *volumes.NativeReady, gone *volumes.NativeRemoved, want state.Code) {
	f.t.Helper()
	j := f.creation(scope)
	r := VolumeCreateReport{Operation: "create", Schema: 1, Scope: scope, Epoch: f.s.ModuleEpoch(), RootRevision: f.s.Object(VolumesKey).Revision, Revision: j.Revision, At: 2, Prepared: prepared, Ready: ready, Gone: gone}
	r.Signature = ed25519.Sign(f.node, VolumeCreateReportBytes(r))
	raw, _ := json.Marshal(r)
	cmd, err := f.p.ResolveVolumeCreateReport(f.s, f.p.TrustRoot, raw)
	if err != nil {
		if want != state.Forbidden {
			f.t.Fatal("report parse", err)
		}
		return
	}
	n, result, err := state.ApplyAdmitted(f.s, f.s.Index()+1, cmd, f.p.Validate, f.p.Reduce, f.p.AdmitModule)
	if err != nil || result.Code != want {
		f.t.Fatal("creation report", result.Code, want, err)
	}
	f.s = n
}

func (f *nodeStorageFixture) fixedReady(scope volumes.Scope, seed byte) volumes.NativeReady {
	f.t.Helper()
	j := f.creation(scope)
	if j.Fixed == nil {
		f.t.Fatal("not a fixed selection")
	}
	directory := j.Fixed.Root.Directory
	directory.FilesystemPath, directory.Handle, directory.Inode = j.Fixed.FilesystemPath(), bytes.Repeat([]byte{seed}, 8), uint64(seed)
	fixed := nodestorage.FixedDirectory{Root: j.Fixed.Root, RootDirectory: j.Fixed.Root.Directory, Path: j.Fixed.Path, Directory: directory}
	r := volumes.NativeReady{Schema: 1, Spec: j.Spec, Generation: scope.Generation, Owner: volumes.Owner{Node: j.Spec.Node, Key: j.Spec.NodeKey, Native: volumes.FixedNativeName(scope)}, Fixed: &fixed}
	r.Signature = ed25519.Sign(f.node, volumes.NativeReadyBytes(r))
	if r.Verify() != nil {
		f.t.Fatal("invalid simulated physical binding")
	}
	return r
}

func (f *nodeStorageFixture) fixedGone(j VolumeCreation) volumes.NativeRemoved {
	f.t.Helper()
	r := volumes.NativeRemoved{Schema: 1, Scope: j.Spec.Scope, Owner: volumes.Owner{Node: j.Spec.Node, Key: j.Spec.NodeKey, Native: volumes.FixedNativeName(j.Spec.Scope)}, Key: volumes.NativeKey(j.Spec), Generation: j.Spec.Scope.Generation, DeleteRevision: j.Revision, DataRetained: true}
	r.Signature = ed25519.Sign(f.node, volumes.NativeRemovedBytes(r))
	return r
}

func (f *nodeStorageFixture) unregisterReport(scope volumes.Scope, retained bool, want state.Code) {
	f.t.Helper()
	v, err := f.p.Volumes(f.s)
	if err != nil {
		f.t.Fatal(err)
	}
	core, ok := v.Volume(scope)
	if !ok {
		f.t.Fatal("missing fixed Volume")
	}
	owner, _ := core.Owner()
	proof := volumes.NativeRemoved{Schema: 1, Scope: scope, Owner: owner, Key: volumes.FixedNativeKey(scope), Generation: scope.Generation, DeleteRevision: core.DeleteRevision(), DataRetained: retained}
	proof.Signature = ed25519.Sign(f.node, volumes.NativeRemovedBytes(proof))
	r := VolumeDeleteReport{Operation: "delete", Schema: 1, Epoch: f.s.ModuleEpoch(), RootRevision: f.s.Object(VolumesKey).Revision, At: 2, Proof: proof}
	raw, _ := json.Marshal(r)
	cmd, err := f.p.ResolveVolumeDeleteReport(f.s, f.p.TrustRoot, raw)
	if err != nil {
		if want != state.Forbidden {
			f.t.Fatal(err)
		}
		return
	}
	n, result, err := state.ApplyAdmitted(f.s, f.s.Index()+1, cmd, f.p.Validate, f.p.Reduce, f.p.AdmitModule)
	if err != nil || result.Code != want {
		f.t.Fatal("unregister report", result.Code, want, err)
	}
	f.s = n
}

func TestFixedRegistrationReservesExistingSelectionAndNeverOverwritesNativeFact(t *testing.T) {
	f, q := fixedRegistrationFixture(t)
	bad := q
	bad.RootGeneration++
	f.apply("manager", "register-fixed-volume", 0, bad, state.Forbidden)
	bad = q
	bad.Scope.App = "synthetic-app"
	f.apply("manager", "register-fixed-volume", 0, bad, state.Invalid)
	bad = q
	bad.Path = "/mnt/foreign/database"
	f.apply("manager", "register-fixed-volume", 0, bad, state.Invalid)
	f.apply("manager", "register-fixed-volume", 0, q, state.Applied)
	j := f.creation(q.Scope)
	if j.Fixed == nil || j.Phase != "Reserved" || j.Ready != nil || j.Spec.FixedDigest == "" {
		t.Fatal("reservation fabricated native Ready")
	}
	root := f.root()
	v, _ := f.p.Volumes(f.s)
	if registeredOnRoot(v, root.Reference(f.p.Cluster)) != 1 {
		t.Fatal("pending registration not charged to root")
	}
	bad = q
	bad.Scope.ID = "alias"
	f.apply("manager", "register-fixed-volume", 0, bad, state.ConditionFailed)
	bad.Path += "/child"
	f.apply("manager", "register-fixed-volume", 0, bad, state.ConditionFailed)
	f.creationReport(q.Scope, true, nil, nil, state.Applied)
	ready := f.fixedReady(q.Scope, 10)
	f.creationReport(q.Scope, false, &ready, nil, state.Applied)
	v, err := f.p.Volumes(f.s)
	if err != nil {
		t.Fatal(err)
	}
	core, ok := v.Volume(q.Scope)
	if !ok || !core.Fixed() || core.Scope().App != "" {
		t.Fatal("registration did not use shared tenant Volume core")
	}
	changed := f.fixedReady(q.Scope, 11)
	if sameVolumeNative(ready, changed) || VolumeNativeDigest(ready) == VolumeNativeDigest(changed) {
		t.Fatal("selection digest replaced complete physical binding identity")
	}
	// A node signature on another leaf is another observation, never license
	// to replace the original registered binding after Ready.
	f.creationReport(q.Scope, false, &changed, nil, state.Forbidden)
	v, err = f.p.Volumes(f.s)
	if err != nil {
		t.Fatal(err)
	}
	current, ok := v.Native("tenant", "", "database")
	if !ok || !sameVolumeNative(current, ready) {
		t.Fatal("physical registration overwritten")
	}
	digest := j.Fixed.Digest()
	if j.Spec.FixedDigest != hex.EncodeToString(digest[:]) {
		t.Fatal("accepted selection not frozen before discovery")
	}
	f.apply("manager", "delete-volume", core.Revision(), q.Scope, state.NotMet)
}

func TestFixedUnregisterRetainsOriginalHistoryAndRequiresHigherGeneration(t *testing.T) {
	f, q := fixedRegistrationFixture(t)
	f.apply("manager", "register-fixed-volume", 0, q, state.Applied)
	f.creationReport(q.Scope, true, nil, nil, state.Applied)
	ready := f.fixedReady(q.Scope, 12)
	f.creationReport(q.Scope, false, &ready, nil, state.Applied)
	f.apply("manager", "acquire-volume", 1, VolumeAcquire{Scope: q.Scope, Consumer: "writer", Generation: 1, Writable: true}, state.Applied)
	v, _ := f.p.Volumes(f.s)
	core, _ := v.Volume(q.Scope)
	f.apply("manager", "unregister-fixed-volume", core.Revision(), q.Scope, state.VolumeInUse)
	consumer := core.Consumers()[0]
	closed := volumes.Gone{Scope: q.Scope, Consumer: consumer, Stopped: true, MountsGone: true}
	closed.Signature = ed25519.Sign(f.node, volumes.GoneBytes(closed))
	f.apply("manager", "release-volume", core.Revision(), closed, state.Applied)
	v, _ = f.p.Volumes(f.s)
	core, _ = v.Volume(q.Scope)
	f.apply("manager", "unregister-fixed-volume", core.Revision(), q.Scope, state.Applied)
	f.unregisterReport(q.Scope, false, state.Forbidden)
	f.unregisterReport(q.Scope, true, state.Applied)
	old := f.creation(q.Scope)
	if old.Phase != "Unregistered" || old.Gone == nil || !old.Gone.DataRetained || old.Unregister == nil || old.Unregister.VerifyOriginal(f.p.Cluster) != nil || !sameVolumeNative(*old.Ready, ready) {
		t.Fatal("unregister erased original/physical/history proof")
	}
	f.apply("manager", "register-fixed-volume", 0, q, state.ConditionFailed)
	next := q
	next.Scope.Generation++
	f.apply("manager", "register-fixed-volume", 0, next, state.Applied)
	root := f.root()
	f.apply("admin", "drain-node-storage", root.Revision, NodeStorageSelection{"node-a", "hdd"}, state.Applied)
	if _, err := f.p.VolumeCreatePermit(f.s, f.p.TrustRoot, next.Scope); err == nil {
		t.Fatal("Drain allowed pending native registration to start")
	}
	root = f.root()
	closure := nodestorage.RootClosed{Schema: 1, Root: root.Reference(f.p.Cluster), NoUsers: true, NoPending: true}
	closure.Signature = ed25519.Sign(f.node, nodestorage.RootClosedBytes(closure))
	previous := NodeStorageReport{Schema: 1, Cluster: f.p.Cluster, Reporter: [32]byte(f.node.Public().(ed25519.PublicKey)), Action: "closed", Expected: root.Revision, Epoch: 1, RootRevision: f.s.Object(NodeStorageKey).Revision, Index: f.s.Index(), Closed: &closure}
	previous.Signature = ed25519.Sign(f.node, NodeStorageReportBytes(previous))
	originalCommand, err := previous.Command()
	if err != nil {
		t.Fatal(err)
	}
	f.report(NodeStorageReport{Action: "closed", Expected: root.Revision, Closed: &closure}, f.node, state.NotMet)
	f.apply("manager", "cancel-volume-create", 1, next.Scope, state.Applied)
	if _, err := f.p.VolumeCreatePermit(f.s, f.p.TrustRoot, next.Scope); err != nil {
		t.Fatal("Drain prevented original cleanup", err)
	}
	gone := f.fixedGone(f.creation(next.Scope))
	f.creationReport(next.Scope, false, nil, &gone, state.Applied)
	n, replayed, err := state.ApplyAdmitted(f.s, f.s.Index()+1, originalCommand, f.p.Validate, f.p.Reduce, f.p.AdmitModule)
	if err != nil || replayed.Code != state.NotMet {
		t.Fatal("old closure request lost its original rejection", replayed.Code, err)
	}
	f.s = n
	f.report(NodeStorageReport{Action: "closed", Expected: root.Revision, Closed: &closure}, f.node, state.Applied)
	root = f.root()
	f.apply("admin", "remove-node-storage", root.Revision, NodeStorageSelection{"node-a", "hdd"}, state.Applied)
	encoded, err := state.Encode(f.s)
	if err != nil {
		t.Fatal(err)
	}
	f.s, err = state.Decode(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if f.creation(q.Scope).Phase != "Unregistered" || f.creation(next.Scope).Phase != "Cancelled" {
		t.Fatal("Snapshot/root removal lost terminal generation floors/history")
	}
}

// A fixed Volume registered on the node's default storage root (all tenants,
// no tenant list) reserves, is permitted to its node and reaches Ready.
func TestFixedRegistrationOnDefaultRoot(t *testing.T) {
	f := newNodeStorageFixture(t)
	root := f.imagesDefaultRoot()
	for _, tenant := range []string{"", "tenant"} {
		f.apply("admin", "set-node-quota", 0, tenancy.NodeLimit{Tenant: tenant, Node: "node-a", Owner: f.p.TrustRoot, Capacity: workload.Resources{CPU: 100, Memory: 1 << 20}, Networks: 1, MaxConsumers: 4}, state.Applied)
	}
	q := VolumeFixedRegister{Scope: volumes.Scope{Cluster: f.p.Cluster, Tenant: "tenant", ID: "database", Generation: 1}, Node: "node-a", Storage: nodestorage.DefaultRootID, RootGeneration: root.Generation, Path: root.Definition.Path + "/database", QuotaMode: "observe"}
	f.apply("manager", "register-fixed-volume", 0, q, state.Applied)
	j := f.creation(q.Scope)
	if j.Fixed == nil || j.Fixed.Root.Root.ID != nodestorage.DefaultRootID || j.Phase != "Reserved" {
		t.Fatal("default root registration", j.Phase, j.Fixed)
	}
	if _, err := f.p.VolumeCreatePermit(f.s, f.p.TrustRoot, q.Scope); err != nil {
		t.Fatal("default root permit refused to its own node", err)
	}
}

// A path relative to the tenant's directory resolves under the committed
// root; Raft keeps it as written. Without the feature the entry keeps the old
// verdict (a selection path is absolute), and the absolute form is unchanged.
func TestFixedRegistrationRelativePath(t *testing.T) {
	f, q := fixedRegistrationFixture(t)
	rel := q
	rel.Path = "database"
	f.features = buildinfo.Features{}
	f.apply("manager", "register-fixed-volume", 0, rel, state.Invalid)
	f.features = pathsFeature(t)
	bad := rel
	for _, p := range []string{"../escape", "a/../b", "a//b", "/mnt/hdd/../x/y", "", "a b", "a/./b", "a/b/c/d/e/f/g/h/i"} {
		bad.Path = p
		f.apply("manager", "register-fixed-volume", 0, bad, state.Invalid)
	}
	f.apply("manager", "register-fixed-volume", 0, rel, state.Applied)
	j := f.creation(rel.Scope)
	if j.Fixed == nil || j.Fixed.Path != "/mnt/hdd/tenants/tenant/database" {
		t.Fatal("not resolved under the tenant directory", j.Fixed)
	}
	var stored VolumeFixedRegister
	if err := json.Unmarshal(j.Origin.Change.Payload, &stored); err != nil || stored.Path != "database" {
		t.Fatal("Raft must keep the path as written", stored.Path, err)
	}
	v, _ := f.p.Volumes(f.s)
	users, err := f.p.Catalog(f.s)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.p.validateFixedCreation(users, v, creationKey(rel.Scope), j); err != nil {
		t.Fatal("stored creation does not re-validate", err)
	}
	// The same physical subtree cannot be registered again by another name.
	again := q
	again.Scope.ID = "alias"
	again.Path = "/mnt/hdd/tenants/tenant/database"
	f.features = buildinfo.Features{}
	f.apply("manager", "register-fixed-volume", 0, again, state.ConditionFailed)
}

// The absolute registration is byte-identical to before: its selection path
// and digest are exactly what the pre-feature code froze.
func TestFixedRegistrationAbsolutePathUnchanged(t *testing.T) {
	f, q := fixedRegistrationFixture(t)
	f.features = buildinfo.Features{}
	f.apply("manager", "register-fixed-volume", 0, q, state.Applied)
	j := f.creation(q.Scope)
	if j.Fixed == nil || j.Fixed.Path != "/mnt/hdd/database" {
		t.Fatal("absolute path rewritten", j.Fixed)
	}
	d := j.Fixed.Digest()
	if j.Spec.FixedDigest != hex.EncodeToString(d[:]) {
		t.Fatal("digest not frozen")
	}
}

func pathsFeature(t *testing.T) buildinfo.Features {
	t.Helper()
	f, ok := buildinfo.NewFeatures(buildinfo.StorageVolumeRegisterPathsV1)
	if !ok {
		t.Fatal("feature not accepted")
	}
	return f
}

// unregisteredWithBackupRecord registers a fixed Volume, leaves a failed
// backup record on it and unregisters it.
func unregisteredWithBackupRecord(t *testing.T) (*nodeStorageFixture, VolumeFixedRegister) {
	t.Helper()
	f, q := fixedRegistrationFixture(t)
	f.apply("manager", "register-fixed-volume", 0, q, state.Applied)
	f.creationReport(q.Scope, true, nil, nil, state.Applied)
	ready := f.fixedReady(q.Scope, 12)
	f.creationReport(q.Scope, false, &ready, nil, state.Applied)
	for _, tenant := range []string{"", "tenant"} {
		f.apply("admin", "set-volume-backup-limit", 0, VolumeBackupLimit{Tenant: tenant, Node: "node-a", Bytes: 1 << 20, Count: 4}, state.Applied)
	}
	view := func() Volumes {
		v, err := f.p.Volumes(f.s)
		if err != nil {
			t.Fatal("the book does not read", err)
		}
		return v
	}
	core := func() volumes.State {
		c, ok := view().Volume(q.Scope)
		if !ok {
			t.Fatal("volume")
		}
		return c
	}
	f.apply("manager", "begin-volume-backup", core().Revision(), VolumeBackupBegin{Scope: q.Scope, ID: "one", MaxBytes: 65536, MaxEntries: 16, Compatibility: [32]byte{1}}, state.Applied)
	job, _ := view().Backup(q.Scope, "one")
	g := volumes.Gone{Scope: q.Scope, Consumer: job.Binding.Consumer, Stopped: true, MountsGone: true}
	g.Signature = ed25519.Sign(f.node, volumes.GoneBytes(g))
	r := VolumeBackupReport{Schema: 1, Scope: q.Scope, ID: "one", Epoch: f.s.ModuleEpoch(), RootRevision: f.s.Object(VolumesKey).Revision, Revision: job.Revision, At: 2, Binding: job.Binding.Digest(), Kind: "failed", Closed: &g, DirectorySynced: true, ArtifactGone: true, Failure: "copy-failed"}
	r.Signature = ed25519.Sign(f.node, VolumeBackupReportBytes(r))
	raw, _ := json.Marshal(r)
	cmd, err := f.p.ResolveVolumeBackupReport(f.s, f.p.TrustRoot, raw)
	if err != nil {
		t.Fatal(err)
	}
	next, result, err := state.ApplyAdmitted(f.s, f.s.Index()+1, cmd, f.p.Validate, f.p.Reduce, f.p.AdmitModule)
	if err != nil || result.Code != state.Applied {
		t.Fatal("backup report", result.Code, err)
	}
	f.s = next
	f.apply("manager", "unregister-fixed-volume", core().Revision(), q.Scope, state.Applied)
	f.unregisterReport(q.Scope, true, state.Applied)
	return f, q
}

// Without deleted-name-reuse on the entry the reducer writes what it always
// wrote: the digest is the one of the build before the retired list. The
// serving server refuses to propose such an entry.
func TestFixedRegistrationWithoutNameReuseWritesTheSameBook(t *testing.T) {
	f, q := unregisteredWithBackupRecord(t)
	q.Scope.Generation++
	f.apply("manager", "register-fixed-volume", 0, q, state.Applied)
	raw, _, err := readCheckpoint(f.s, VolumesKey, f.p.Cluster, f.p.TrustRoot)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	if got := hex.EncodeToString(sum[:]); got != goldenFixedAgain {
		t.Fatal("the book differs from the earlier build's:", got)
	}
}

const goldenFixedAgain = "28d8fbe75b0bf0572fb6c4b2c466623e841694ec774eb1c140e45c05fcdf7f4b"

// An entry that names deleted-name-reuse takes the name and leaves a book
// that reads.
func TestFixedRegistrationAgainWithBackups(t *testing.T) {
	f, q := unregisteredWithBackupRecord(t)
	view := func() Volumes {
		v, err := f.p.Volumes(f.s)
		if err != nil {
			t.Fatal("the book does not read", err)
		}
		return v
	}
	again := q
	again.Scope.Generation++
	features, _ := buildinfo.NewFeatures(buildinfo.AppDeletedNameReuseV1)
	op := UserOperation{Change: Change{Action: "register-fixed-volume"}}
	op.Change.Payload, _ = json.Marshal(again)
	if f.p.FixedNameNeedsNewerBuild(f.s, op, buildinfo.Features{}) == "" || f.p.FixedNameNeedsNewerBuild(f.s, op, features) != "" {
		t.Fatal("the pre-check does not follow the entry's features")
	}
	// In a cluster with both features the entry names both, and a lost reply
	// finds the receipt of an entry written with none, one or both.
	both, _ := buildinfo.NewFeatures(buildinfo.StateRefusalCodesV1, buildinfo.AppDeletedNameReuseV1)
	codes, _ := buildinfo.NewFeatures(buildinfo.StateRefusalCodesV1)
	got, err := f.p.CommandFeatures(op, f.s, both)
	if err != nil || got != both {
		t.Fatal("the entry does not name both", got, err)
	}
	for _, want := range []buildinfo.Features{{}, codes, both} {
		if !slices.Contains(receiptFeatureSets(op), want) {
			t.Fatal("the receipt lookup does not try", want)
		}
	}
	f.features = features
	f.apply("manager", "register-fixed-volume", 0, again, state.Applied)
	f.features = buildinfo.Features{}
	f.creationReport(again.Scope, true, nil, nil, state.Applied)
	ready := f.fixedReady(again.Scope, 13)
	f.creationReport(again.Scope, false, &ready, nil, state.Applied)
	if _, ok := view().Backup(q.Scope, "one"); ok || len(view().retired) != 0 {
		t.Fatal("a failed backup keeps the old row")
	}
}

// With state-refusal-codes on the entry each refused registration says why;
// without it the verdict is the revision conflict it was.
func TestFixedRegistrationSaysWhyItRefuses(t *testing.T) {
	f, q := fixedRegistrationFixture(t)
	limit := uint64(2 << 20)
	f.apply("admin", "set-node-storage-policy", f.root().Revision, NodeStoragePolicy{Node: "node-a", ID: "hdd", CapacityBytes: &limit}, state.Applied)
	for _, tenant := range []string{"", "tenant"} {
		f.apply("admin", "set-volume-backup-limit", 0, VolumeBackupLimit{Tenant: tenant, Node: "node-a", Bytes: 64 << 20, Count: 8, StagingBytes: 64 << 20, StagingCount: 2, Original: &OriginalVolumeLimit{Bytes: 64 << 20, Count: 8}}, state.Applied)
	}
	q.RootGeneration = f.root().Generation
	unsized, large := q, q
	large.CapacityBytes = limit + 1
	f.apply("manager", "register-fixed-volume", 0, unsized, state.ConditionFailed)

	coded, ok := buildinfo.NewFeatures(buildinfo.StateRefusalCodesV1)
	if !ok {
		t.Fatal("features")
	}
	f.features = coded
	refused := func(action string, expected uint64, payload any, why refusal.Entry, code string) {
		t.Helper()
		actor := "manager"
		if action == "set-volume-capacity" {
			actor = "admin"
		}
		f.apply(actor, action, expected, payload, state.NotMet)
		if f.last.Reason != why.Text || f.last.ReasonCode != code {
			t.Fatalf("%s: %q %q, want %q %q", action, f.last.Reason, f.last.ReasonCode, why.Text, code)
		}
	}
	refused("register-fixed-volume", 0, unsized, refusal.VolumeSizeNeeded, "")

	q.CapacityBytes = 1 << 20
	f.apply("manager", "register-fixed-volume", 0, q, state.Applied)
	f.creationReport(q.Scope, true, nil, nil, state.Applied)
	ready := f.fixedReady(q.Scope, 10)
	f.creationReport(q.Scope, false, &ready, nil, state.Applied)

	refused("register-fixed-volume", 0, func() VolumeFixedRegister { x := unsized; x.Scope.ID = "other"; return x }(), refusal.VolumeSizeNeeded, "VOLUME_SIZE_NEEDED")
	large.Scope.ID, large.Path = "other", "/mnt/hdd/other"
	refused("register-fixed-volume", 0, large, refusal.StorageNoRoom, "STORAGE_NO_ROOM")
	taken := q
	taken.Path = "/mnt/hdd/elsewhere"
	refused("register-fixed-volume", 0, taken, refusal.VolumeNameTaken, "VOLUME_EXISTS")
	alias := q
	alias.Scope.ID = "alias"
	refused("register-fixed-volume", 0, alias, refusal.VolumePathOverlap, "VOLUME_PATH_OVERLAP")

	v, err := f.p.Volumes(f.s)
	if err != nil {
		t.Fatal(err)
	}
	core, ok := v.Volume(q.Scope)
	if !ok {
		t.Fatal("no volume")
	}
	refused("set-volume-capacity", core.Revision(), VolumeCapacity{Scope: q.Scope, Native: VolumeNativeDigest(ready), Bytes: 8 << 20}, refusal.StorageNoRoom, "STORAGE_NO_ROOM")
}

func TestRegisterAndCapacityEntriesNameRefusalCodes(t *testing.T) {
	p := Policy{}
	cluster, _ := buildinfo.NewFeatures(buildinfo.StateRefusalCodesV1)
	for _, action := range []string{"register-fixed-volume", "set-volume-capacity"} {
		op := UserOperation{Change: Change{Action: action}}
		got, err := p.CommandFeatures(op, state.State{}, cluster)
		if err != nil || !got.Has(buildinfo.StateRefusalCodesV1) {
			t.Fatal(action, got, err)
		}
		found := false
		for _, set := range receiptFeatureSets(op) {
			found = found || set == got
		}
		if !found {
			t.Fatal(action, "the receipt lookup does not try", got)
		}
		if old, err := p.CommandFeatures(op, state.State{}, buildinfo.Features{}); err != nil || old.Has(buildinfo.StateRefusalCodesV1) {
			t.Fatal(action, "named in a cluster without it", old, err)
		}
	}
}
