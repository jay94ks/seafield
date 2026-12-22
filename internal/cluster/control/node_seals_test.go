// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/hex"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/config"
)

func (f *backupCoreFixture) sealReport(key ed25519.PrivateKey, seal [32]byte, rootRevision uint64, want state.Code) {
	f.t.Helper()
	report := NodeSealReport{Schema: 1, Cluster: f.p.Cluster, Reporter: [32]byte(key.Public().(ed25519.PublicKey)), RootRevision: rootRevision, Epoch: f.s.ModuleEpoch(), At: 10, Seal: seal}
	report.Signature = ed25519.Sign(key, NodeSealBytes(report))
	cmd, err := report.Command()
	if err != nil {
		f.t.Fatal(err)
	}
	if want == state.Forbidden {
		if f.p.AdmitModule(f.s, cmd) {
			f.t.Fatal("report admitted")
		}
	}
	next, r, err := state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
	if err != nil || r.Code != want {
		f.t.Fatal("seal report", r.Code, want, err)
	}
	f.s = next
}

// A member publishes its own seal key: signed by its identity key, at the
// object's current revision, changing nothing twice; a stranger or a stale
// revision is refused; and the committed answer follows membership.
func TestNodeSealReportPublishesTheMembersOwnKey(t *testing.T) {
	f := newBackupCore(t)
	node := [32]byte(f.node.Public().(ed25519.PublicKey))
	seal := [32]byte{9}
	if _, ok := f.p.NodeSealKey(f.s, node); ok {
		t.Fatal("a node that published nothing has a seal key")
	}
	f.sealReport(f.admin, seal, 0, state.Forbidden) // a key that is no member
	f.sealReport(f.node, [32]byte{}, 0, state.Forbidden)
	f.sealReport(f.node, seal, 7, state.Invalid) // stale revision
	f.sealReport(f.node, seal, 0, state.Applied)
	if got, ok := f.p.NodeSealKey(f.s, node); !ok || got != seal {
		t.Fatalf("NodeSealKey %x %v after the report", got, ok)
	}
	rev := f.s.Object(NodeSealsKey).Revision
	f.sealReport(f.node, seal, rev, state.NotMet) // the same key again changes nothing
	next := [32]byte{8}
	f.sealReport(f.node, next, rev, state.Applied) // a re-key replaces it
	if got, _ := f.p.NodeSealKey(f.s, node); got != next {
		t.Fatal("a re-key did not replace the seal key")
	}
	if _, ok := f.p.NodeSealKey(f.s, [32]byte{5}); ok {
		t.Fatal("a key that is no member has a seal key")
	}
	// The object survives the snapshot codec.
	raw, err := state.Encode(f.s)
	if err != nil {
		t.Fatal(err)
	}
	back, err := state.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := f.p.NodeSealKey(back, node); !ok || got != next {
		t.Fatal("the seal key did not survive a snapshot")
	}
}

// Publishing a seal key must never fail a membership change that was read
// before it: the seal key lives in its own object, so the members object's
// revision, the CAS of every join and invite, does not move (pr-check found
// joins failing with "the member directory changed" when it did).
func TestNodeSealReportNeverMovesTheMembersObject(t *testing.T) {
	f := newBackupCore(t)
	before := f.s.Object(MembersKey).Revision
	f.sealReport(f.node, [32]byte{9}, 0, state.Applied)
	if got := f.s.Object(MembersKey).Revision; got != before {
		t.Fatalf("a seal report moved the members object %d -> %d", before, got)
	}
	// An invitation prepared before the report still applies after it.
	joiner := ed25519.NewKeyFromSeed(make([]byte, 32))
	f.apply("invite", "invite-node", 0, NodeInvitation{Peer: config.Peer{ID: "node-b", Key: hex.EncodeToString(joiner.Public().(ed25519.PublicKey)), Endpoint: "127.0.0.1:8002"}, JoinID: "join-b"}, state.Applied)
	f.sealReport(f.node, [32]byte{10}, f.s.Object(NodeSealsKey).Revision, state.Applied)
	if _, ok := f.p.NodeSealKey(f.s, [32]byte(joiner.Public().(ed25519.PublicKey))); ok {
		t.Fatal("an invited node that is no member yet has a seal key")
	}
}
