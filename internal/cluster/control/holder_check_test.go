// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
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
	needs, err := f.p.holderItems(f.s, cands)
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
