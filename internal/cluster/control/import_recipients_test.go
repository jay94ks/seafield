// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

func (f *nodeStorageFixture) publishSeal(seal [32]byte) {
	f.t.Helper()
	report := NodeSealReport{Schema: 1, Cluster: f.p.Cluster, Reporter: [32]byte(f.node.Public().(ed25519.PublicKey)), RootRevision: f.s.Object(NodeSealsKey).Revision, Epoch: f.s.ModuleEpoch(), At: 10, Seal: seal}
	report.Signature = ed25519.Sign(f.node, NodeSealBytes(report))
	cmd, err := report.Command()
	if err != nil {
		f.t.Fatal(err)
	}
	next, r, err := state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
	if err != nil || r.Code != state.Applied {
		f.t.Fatal("seal report", r.Code, err)
	}
	f.s = next
}

// The recipients of an import are the committed voters that published a seal
// key with its signed report, only while the window is open; the document
// verifies, its fingerprint covers cluster, epoch and every key, and any
// tampering breaks one of them.
func TestImportRecipientsAreTheVotersOwnSignedSealKeys(t *testing.T) {
	f := newNodeStorageFixture(t)
	if r, _, err := f.p.ImportRecipients(f.s); err != nil || len(r.Voters) != 0 || r.Epoch != 0 {
		t.Fatalf("a closed window has recipients: %+v %v", r, err)
	}
	f.apply("admin", OpenImportKeyAction, 0, ImportKeyChange{}, state.Applied)
	if r, missing, err := f.p.ImportRecipients(f.s); err != nil || len(r.Voters) != 0 || len(missing) != 1 || r.Verify() == nil || len(r.Voters) >= Quorum(len(r.Voters)+len(missing)) {
		t.Fatalf("a voter that published nothing is a recipient: %+v %v", r, err)
	}
	seal := [32]byte{9}
	f.publishSeal(seal)
	r, missing, err := f.p.ImportRecipients(f.s)
	if err != nil || len(missing) != 0 || len(r.Voters) != 1 || r.Voters[0].Seal != seal || r.Epoch != 1 {
		t.Fatalf("recipients after the voter published: %+v %v", r, err)
	}
	if err := r.Verify(); err != nil {
		t.Fatal("the document does not verify", err)
	}
	fp := r.Fingerprint()
	if fp == "" || fp != r.Fingerprint() {
		t.Fatal("the fingerprint is not stable")
	}
	for name, edit := range map[string]func(*ImportRecipients){
		"epoch":     func(r *ImportRecipients) { r.Epoch++ },
		"cluster":   func(r *ImportRecipients) { r.Cluster[0]++ },
		"seal key":  func(r *ImportRecipients) { r.Voters[0].Seal[0]++ },
		"voter key": func(r *ImportRecipients) { r.Voters[0].Key[0]++ },
		"signature": func(r *ImportRecipients) {
			r.Voters[0].Report.Signature = append([]byte{}, r.Voters[0].Report.Signature...)
			r.Voters[0].Report.Signature[0]++
		},
		"duplicate": func(r *ImportRecipients) { r.Voters = append(r.Voters, r.Voters[0]) },
		"empty":     func(r *ImportRecipients) { r.Voters = nil },
	} {
		c := r
		c.Voters = append([]ImportRecipient{}, r.Voters...)
		edit(&c)
		if c.Verify() == nil && c.Fingerprint() == fp {
			t.Fatalf("%s: a changed document verified with the same fingerprint", name)
		}
	}
	// A seal key moved by a re-key is the one the document carries.
	f.publishSeal([32]byte{8})
	if r, _, _ = f.p.ImportRecipients(f.s); len(r.Voters) != 1 || r.Voters[0].Seal != ([32]byte{8}) || r.Verify() != nil || r.Fingerprint() == fp {
		t.Fatal("a re-key did not change the document", r.Voters)
	}
	// Revoked: no recipients.
	f.apply("admin", RevokeImportKeyAction, 1, ImportKeyChange{}, state.Applied)
	if r, _, _ = f.p.ImportRecipients(f.s); len(r.Voters) != 0 {
		t.Fatal("a revoked window has recipients")
	}
}

// A document is shown only when a majority of the voters have a valid signed
// seal key; the fewest is a majority of the current voters.
func TestImportRecipientsQuorumIsAMajorityOfVoters(t *testing.T) {
	for total, want := range map[int]int{1: 1, 2: 2, 3: 2, 4: 3, 5: 3} {
		if got := Quorum(total); got != want {
			t.Fatalf("Quorum(%d) = %d, want %d", total, got, want)
		}
	}
}

// Three voters, one with a valid proof: the document is not enough, the other
// two are named by node name and key; a majority is enough; a voter whose proof
// does not match is missing, never listed.
func TestImportRecipientsNameTheVotersThatAreMissing(t *testing.T) {
	voters := []namedVoter{{[32]byte{3}, "node-c"}, {[32]byte{1}, "node-a"}, {[32]byte{2}, "node-b"}}
	have := map[[32]byte]bool{{1}: true}
	proof := func(k [32]byte) (NodeSealReport, bool) {
		return NodeSealReport{Reporter: k, Seal: [32]byte{9}}, have[k]
	}
	listed, missing := splitVoters(append([]namedVoter{}, voters...), proof)
	if len(listed) != 1 || listed[0].Key != ([32]byte{1}) || len(missing) != 2 || missing[0].Name != "node-b" || missing[1].Name != "node-c" {
		t.Fatalf("listed %v missing %v", listed, missing)
	}
	if Enough(len(listed), 3) {
		t.Fatal("one of three voters is enough")
	}
	have[[32]byte{2}] = true
	if listed, missing = splitVoters(append([]namedVoter{}, voters...), proof); !Enough(len(listed), 3) || len(missing) != 1 || missing[0].Name != "node-c" {
		t.Fatalf("a majority is not enough: %v %v", listed, missing)
	}
	if Enough(0, 1) || !Enough(1, 1) || Enough(1, 2) || !Enough(2, 2) {
		t.Fatal("Enough does not follow the majority")
	}
}
