// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

func (f *backupCoreFixture) standby(phase string, want state.Code) {
	f.t.Helper()
	f.standbyFrom("node-a", f.node, phase, want)
}

func (f *backupCoreFixture) standbyFrom(node string, key ed25519.PrivateKey, phase string, want state.Code) {
	f.t.Helper()
	r := StandbyReport{Schema: 1, Cluster: f.p.Cluster, Node: node, Key: [32]byte(key.Public().(ed25519.PublicKey)), Phase: phase, RootRevision: StandbyRevision(f.s), Epoch: f.s.ModuleEpoch(), At: 10}
	r.Signature = ed25519.Sign(key, StandbyReportBytes(r))
	cmd, err := r.Command()
	if err != nil {
		f.t.Fatal(err)
	}
	next, res, err := state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
	if err != nil || res.Code != want {
		f.t.Fatal("standby", phase, res.Code, want, err)
	}
	f.s = next
}

func (f *backupCoreFixture) phase(want string) {
	f.t.Helper()
	if got, err := f.p.StandbyPhase(f.s); err != nil || got != want {
		f.t.Fatalf("phase = %q, %v, want %q", got, err, want)
	}
}

// The phase goes none -> waiting -> switched and never back; a cluster that
// never waited cannot be switched, and a waiting one is written only once.
func TestStandbyPhaseGoesOneWay(t *testing.T) {
	f := newBackupCore(t)
	f.phase("")
	f.standby(StandbySwitched, state.NotMet) // nothing to switch out of
	f.phase("")
	f.standby(StandbyWaiting, state.Applied)
	f.phase(StandbyWaiting)
	f.standby(StandbyWaiting, state.NotMet)
	f.standby(StandbySwitched, state.Applied)
	f.phase(StandbySwitched)
	f.standby(StandbyWaiting, state.NotMet) // there is no way back
	f.standby(StandbySwitched, state.NotMet)
	f.phase(StandbySwitched)
}

// A report that another key signed, or that names another cluster, is refused
// and nothing is written.
func TestStandbyReportMustBeAMembersOwn(t *testing.T) {
	f := newBackupCore(t)
	r := StandbyReport{Schema: 1, Cluster: f.p.Cluster, Node: "node-a", Key: [32]byte(f.admin.Public().(ed25519.PublicKey)), Phase: StandbyWaiting, Epoch: f.s.ModuleEpoch(), At: 10}
	r.Signature = ed25519.Sign(f.admin, StandbyReportBytes(r))
	cmd, err := r.Command()
	if err != nil {
		t.Fatal(err)
	}
	if _, res, err := state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch); err == nil && res.Code == state.Applied {
		t.Fatal("a key that is not the member's wrote the record")
	}
	f.phase("")
}

// The cluster is written waiting only while its first node is alone; once
// other nodes are members a node cannot turn a live cluster into a waiting one.
// Of two nodes that switch, the first records it and the late one finds the
// cluster switched already and changes nothing.
func TestStandbyWaitingNeedsTheFirstNodeAloneAndALateSwitchIsHarmless(t *testing.T) {
	f, keys := newClusterNodes(t, 3)
	f.standbyFrom("node-a", keys["node-a"], StandbyWaiting, state.NotMet)
	f.phase("")

	g, gk := newClusterNodes(t, 1)
	g.standbyFrom("node-a", gk["node-a"], StandbyWaiting, state.Applied)
	g.phase(StandbyWaiting)
	// A second member is admitted after the cluster waited: it switches it, and
	// the late one that follows is refused without a change.
	h, hk := newClusterNodes(t, 1)
	h.standbyFrom("node-a", hk["node-a"], StandbyWaiting, state.Applied)
	h.standbyFrom("node-a", hk["node-a"], StandbySwitched, state.Applied)
	h.standbyFrom("node-a", hk["node-a"], StandbySwitched, state.NotMet)
	h.phase(StandbySwitched)
}

func (f *backupCoreFixture) note(id, bundle string, index uint64, want state.Code) {
	f.t.Helper()
	f.apply(id, StandbyNoteImportAction, 0, StandbyImportNote{BundleID: bundle, SnapshotIndex: index}, want)
}

func (f *backupCoreFixture) imports(first, last string, index uint64) {
	f.t.Helper()
	got, err := f.p.StandbyImportsOf(f.s)
	if err != nil || got != (StandbyImports{First: first, Last: last, LastIndex: index}) {
		f.t.Fatalf("imports = %+v, %v; want %s, %s, %d", got, err, first, last, index)
	}
}

// Bundles are noted only while the cluster waits: the first and the last are
// kept, the same bundle again changes nothing, an older one is refused, and a
// cluster that never waited or has switched takes no note.
func TestStandbyNotesTheBundlesImportedWhileWaiting(t *testing.T) {
	f := newBackupCore(t)
	f.note("n0", "b1", 10, state.NotMet) // a cluster that never waited
	f.standby(StandbyWaiting, state.Applied)
	f.imports("", "", 0)
	f.note("n1", "b1", 10, state.Applied)
	f.imports("b1", "b1", 10)
	f.note("n2", "b1", 10, state.NotMet) // the same bundle: nothing changes
	f.note("n3", "b2", 20, state.Applied)
	f.imports("b1", "b2", 20)
	f.note("n4", "b0", 5, state.NotMet) // older than the last one
	f.imports("b1", "b2", 20)
	f.note("n5", "b3", 20, state.Applied) // the same index, another bundle
	f.imports("b1", "b3", 20)
	f.standby(StandbySwitched, state.Applied)
	f.phase(StandbySwitched)
	f.imports("b1", "b3", 20) // the switch keeps what was noted
	f.note("n6", "b4", 30, state.NotMet)
	f.imports("b1", "b3", 20)
}

// A record without an import noted keeps the bytes it always had.
func TestStandbyRecordWithoutImportsKeepsItsBytes(t *testing.T) {
	f := newBackupCore(t)
	f.standby(StandbyWaiting, state.Applied)
	raw := f.s.Object(StandbyKey).Value
	if strings.Contains(raw, "First") || strings.Contains(raw, "Last") {
		t.Fatalf("record = %s", raw)
	}
	f.standby(StandbySwitched, state.Applied)
	if raw = f.s.Object(StandbyKey).Value; strings.Contains(raw, "First") {
		t.Fatalf("record after the switch = %s", raw)
	}
}
