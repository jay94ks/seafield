// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/credentials"
	"github.com/jay94ks/seafield/internal/nodeseal"
)

// A voter leaves only when the remaining voters' signed receipts show that
// every per-node sealed secret keeps enough holders; a force removal of a dead
// node may go below the floor while some live node still holds each secret,
// and a total loss needs the admin to accept exactly that loss.
func TestVoterRemovalNeedsHolderReceipts(t *testing.T) {
	f := newBackupCore(t)
	keys := map[string]ed25519.PrivateKey{"node-a": f.node}
	for _, n := range []string{"node-b", "node-c"} {
		_, k, _ := ed25519.GenerateKey(rand.Reader)
		keys[n] = k
	}
	pub := func(name string) [32]byte { return [32]byte(keys[name].Public().(ed25519.PublicKey)) }
	// One credential record: the only secret in the cluster.
	f.apply("user", "put-user", 0, access.User{ID: "new-user", Username: "new.user", Enabled: true}, state.Applied)
	c, _ := f.p.Catalog(f.s)
	u, _ := c.User("new-user")
	r := credentials.InitialRequest{Schema: 1, Cluster: f.p.Cluster, Owner: pub("node-a"), Operation: [32]byte{52}, User: u.ID, Username: u.Username, Credential: "password", Profile: credentials.BuiltinProfile, Method: access.Password, ExpectedUserRevision: u.Revision, At: 2}
	record := builtinFixtureRecord(t, bytes.Repeat([]byte{9}, 32), r, []byte("verifier"))
	f.credentialReport(f.node, "put", &record, "", state.Applied)

	// node-a, node-b and node-c remain once node-d is gone.
	cands := [][32]byte{pub("node-a"), pub("node-b"), pub("node-c")}
	members, err := f.p.Members(f.s)
	if err != nil {
		t.Fatal(err)
	}
	needs, err := f.p.holderItems(f.s, members, "node-d", cands)
	if err != nil || len(needs) != 1 || needs[0].Kind != HolderCredential || len(needs[0].Candidates) != 3 {
		t.Fatalf("needs %+v %v", needs, err)
	}
	at := int64(1000)
	receipt := func(name string, missing ...string) nodeseal.HolderReceipt {
		return nodeseal.SignReceipt(nodeseal.HolderReceipt{Cluster: f.p.Cluster, Target: "node-d", Kind: HolderCredential, Set: nodeseal.Expected(needs, pub(name), HolderCredential, missing), Missing: missing, At: at}, keys[name])
	}
	refused := func(forced bool, ev *HolderEvidence, wantCode string) {
		t.Helper()
		w, code := f.p.holderDecide(needs, "node-d", forced, ev, at)
		if code == state.Applied || !strings.Contains(string(joinWrites(w)), wantCode) && wantCode != "" {
			t.Fatalf("forced=%v ev=%v: code %v writes %q (want %s)", forced, ev != nil, code, joinWrites(w), wantCode)
		}
	}
	allowed := func(forced bool, ev *HolderEvidence) {
		t.Helper()
		if w, code := f.p.holderDecide(needs, "node-d", forced, ev, at); code != state.Applied {
			t.Fatalf("forced=%v refused: %v %q", forced, code, joinWrites(w))
		}
	}

	// Planned: Floor(3) = 3, so all three remaining voters must answer.
	refused(false, nil, HolderFloor)
	refused(false, &HolderEvidence{Receipts: []nodeseal.HolderReceipt{receipt("node-a"), receipt("node-b")}}, HolderFloor)
	allowed(false, &HolderEvidence{Receipts: []nodeseal.HolderReceipt{receipt("node-a"), receipt("node-b"), receipt("node-c")}})
	// A receipt that is not for this target counts for nothing.
	other := receipt("node-c")
	other.Target = "node-b"
	refused(false, &HolderEvidence{Receipts: []nodeseal.HolderReceipt{receipt("node-a"), receipt("node-b"), other}}, HolderFloor)
	// One missing item per holder: nothing lost, but under the floor.
	refused(false, &HolderEvidence{Receipts: []nodeseal.HolderReceipt{receipt("node-a"), receipt("node-b"), receipt("node-c", needs[0].Entry.ID)}}, HolderFloor)

	// Force removal of a dead node: one live holder is enough; none is a loss
	// unless the admin accepts exactly it.
	allowed(true, &HolderEvidence{Receipts: []nodeseal.HolderReceipt{receipt("node-a")}})
	refused(true, nil, HolderLost)
	refused(true, &HolderEvidence{AcceptLoss: map[string]int{HolderCredential: 2}}, HolderLost)
	refused(true, &HolderEvidence{AcceptLoss: map[string]int{HolderVault: 1}}, HolderLost)
	allowed(true, &HolderEvidence{AcceptLoss: map[string]int{HolderCredential: 1}})

	// The accepted loss is named, from the same list the counts were checked
	// against, and marked in the directory; a mark counts for the digest it was
	// made for, and the next members entry drops it once the item is replaced.
	lost, _, code := f.p.holderJudge(needs, "node-d", true, &HolderEvidence{AcceptLoss: map[string]int{HolderCredential: 1}}, at)
	if code != state.Applied || len(lost) != 1 || lost[0].Kind != HolderCredential || lost[0].ID != needs[0].Entry.ID || lost[0].Digest != needs[0].Entry.Digest {
		t.Fatalf("the accepted loss was not named: %+v %v", lost, code)
	}
	if lost, _, _ := f.p.holderJudge(needs, "node-d", true, &HolderEvidence{Receipts: []nodeseal.HolderReceipt{receipt("node-a")}}, at); len(lost) != 0 {
		t.Fatalf("an item with a live holder was marked: %+v", lost)
	}
	marked := members.MarkLost(lost)
	if !f.p.keepLost(f.s, marked).IsLost(HolderCredential, needs[0].Entry.ID, needs[0].Entry.Digest) {
		t.Fatal("a mark of a present item was dropped")
	}
	stale := members.MarkLost([]membership.LostSecret{{Kind: HolderCredential, ID: needs[0].Entry.ID, Digest: [32]byte{7}}})
	if len(f.p.keepLost(f.s, stale).Lost) != 0 {
		t.Fatal("a mark for a replaced digest was kept")
	}
	gone := members.MarkLost([]membership.LostSecret{{Kind: HolderCredential, ID: "no-such-record", Digest: needs[0].Entry.Digest}})
	if len(f.p.keepLost(f.s, gone).Lost) != 0 {
		t.Fatal("a mark of a deleted item was kept")
	}
	if names, err := f.p.LostSecrets(f.s); err != nil || len(names) != 0 {
		t.Fatalf("names before any removal: %v %v", names, err)
	}

	// A cluster with no secret at all passes without receipts.
	if _, code := f.p.holderDecide(nil, "node-d", false, nil, at); code != state.Applied {
		t.Fatal("an empty cluster was gated")
	}
}

func joinWrites(w map[string][]byte) string {
	var b strings.Builder
	for _, v := range w {
		b.Write(v)
		b.WriteByte(' ')
	}
	return b.String()
}

// The receipts of one removal are bounded by node count, not by a small fixed
// number: a cluster with many gateway and registry nodes still sends all of
// them, and an absurd list is refused.
func TestHolderEvidenceLimitFollowsTheNodeCount(t *testing.T) {
	receipts := func(n int) *HolderEvidence { return &HolderEvidence{Receipts: make([]nodeseal.HolderReceipt, n)} }
	if !receipts(4 * 100).valid() {
		t.Fatal("receipts of four kinds from a hundred nodes were refused")
	}
	if receipts(4*128 + 1).valid() {
		t.Fatal("more receipts than four kinds from 128 nodes were accepted")
	}
}
