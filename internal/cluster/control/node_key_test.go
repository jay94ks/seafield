// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/ed25519"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

func nodeKeyPublic(t *testing.T, seed byte) string {
	t.Helper()
	pub, err := ssh.NewPublicKey(ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, 32)).Public())
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub))) + " someone@laptop"
}

// A node key needs a shell-allowed requester, a system administrator's
// approval on the item's revision and the toggle on; removal never needs an
// approval, and Raft keeps only the request and its decision.
func TestNodeKeyRequestApproveExtendExpireAndToggle(t *testing.T) {
	f := nodeShellCore(t)
	nodeShellEnable(t, f, "node-b", false)
	aliceKey := nodeShellAlice(t, f)
	nodeShellGrant(t, f, "alice", []string{"node-b"})
	alice := nodeShellSessionFor(t, f, "alice", aliceKey, access.NodeShell, access.Read)
	public := nodeKeyPublic(t, 9)

	// The shell toggle is off on node-a: no request there.
	nodeShellApply(t, f, alice, aliceKey, "key-a", "request-node-key", 0, NodeKeyRequest{Node: "node-a", PublicKey: public}, 10, state.Forbidden)
	nodeShellApply(t, f, alice, aliceKey, "key-b", "request-node-key", 0, NodeKeyRequest{Node: "node-b", PublicKey: public}, 10, state.Applied)
	b, _ := f.p.NodeShells(f.s)
	r, ok := b.NodeKey("node-b")
	if !ok || r.State != "pending" || strings.Contains(r.PublicKey, "laptop") || !strings.HasPrefix(r.Fingerprint, "SHA256:") || r.Until != 10+7*24*3600 || r.Active(b.Policy, 11) {
		t.Fatalf("request = %+v", r)
	}
	if r.Line() != r.PublicKey+" seafield-node-key" {
		t.Fatal(r.Line())
	}
	// One live request per node.
	nodeShellApply(t, f, alice, aliceKey, "key-b2", "request-node-key", 0, NodeKeyRequest{Node: "node-b", PublicKey: nodeKeyPublic(t, 8)}, 11, state.ConditionFailed)
	// The requester cannot approve; the administrator's item names the decision.
	nodeShellApply(t, f, alice, aliceKey, "self-approve", "approve-node-key", b.Revision, NodeKeySelection{Node: "node-b", ID: "key-b"}, 11, state.Forbidden)
	items, err := f.p.ClusterApprovals(f.s, ApprovalReader{Session: f.session, At: 11}, ApprovalFilter{Kinds: []string{ApprovalNodeKey}})
	if err != nil || len(items) != 1 || items[0].ID != "node-b/key-b" || !items[0].CanDecide || items[0].Approve == nil || items[0].Approve.Action != "approve-node-key" || items[0].Revision != b.Revision {
		t.Fatalf("items = %+v %v", items, err)
	}
	if items, _ := f.p.ClusterApprovals(f.s, ApprovalReader{Session: alice, At: 11}, ApprovalFilter{}); len(items) != 0 {
		t.Fatal("non-administrator sees node key items")
	}
	nodeShellApply(t, f, f.session, f.admin, "approve-stale", "approve-node-key", b.Revision-1, NodeKeySelection{Node: "node-b", ID: "key-b"}, 11, state.ConditionFailed)
	nodeShellApply(t, f, f.session, f.admin, "approve", "approve-node-key", b.Revision, NodeKeySelection{Node: "node-b", ID: "key-b"}, 11, state.Applied)
	b, _ = f.p.NodeShells(f.s)
	r, _ = b.NodeKey("node-b")
	if !r.Active(b.Policy, 12) || r.Decision == nil || r.Decision.By == "" || r.ApprovalState(12) != ApprovalApproved || r.Until != 11+7*24*3600 {
		t.Fatalf("approved = %+v", r)
	}
	// Extending is asked for by the requester and decided by a system
	// administrator; Until moves only on approval, to 7 days from it.
	sel := NodeKeySelection{Node: "node-b", ID: "key-b"}
	until := r.Until
	nodeShellApply(t, f, alice, aliceKey, "extend", "extend-node-key", 0, sel, 50, state.Applied)
	nodeShellApply(t, f, alice, aliceKey, "extend-twice", "extend-node-key", 0, sel, 51, state.ConditionFailed)
	b, _ = f.p.NodeShells(f.s)
	r, _ = b.NodeKey("node-b")
	if r.Until != until || !r.Active(b.Policy, 52) || r.ApprovalState(52) != ApprovalPending {
		t.Fatalf("extension asked = %+v", r)
	}
	items, _ = f.p.ClusterApprovals(f.s, ApprovalReader{Session: f.session, At: 52}, ApprovalFilter{Kinds: []string{ApprovalNodeKey}})
	if len(items) != 1 || !items[0].CanDecide || !strings.HasPrefix(items[0].Subject, "extend ") || items[0].RequestedAt != 50000 {
		t.Fatalf("extension items = %+v", items)
	}
	nodeShellApply(t, f, alice, aliceKey, "extend-self", "approve-node-key", b.Revision, sel, 52, state.Forbidden)
	nodeShellApply(t, f, f.session, f.admin, "extend-deny", "deny-node-key", b.Revision, sel, 60, state.Applied)
	b, _ = f.p.NodeShells(f.s)
	r, _ = b.NodeKey("node-b")
	if r.Until != until || !r.Active(b.Policy, 61) || r.ApprovalState(61) != ApprovalApproved || r.ExtendState != "denied" {
		t.Fatalf("extension denied = %+v", r)
	}
	nodeShellApply(t, f, alice, aliceKey, "extend-2", "extend-node-key", 0, sel, 70, state.Applied)
	b, _ = f.p.NodeShells(f.s)
	nodeShellApply(t, f, f.session, f.admin, "extend-approve", "approve-node-key", b.Revision, sel, 80, state.Applied)
	b, _ = f.p.NodeShells(f.s)
	r, _ = b.NodeKey("node-b")
	if r.Until != 80+7*24*3600 || r.ExtendState != "approved" || r.ExtendDecision == nil || !r.Active(b.Policy, r.Until-1) || r.Active(b.Policy, r.Until) || r.ApprovalState(r.Until) != ApprovalExpired {
		t.Fatalf("extended = %+v", r)
	}
	// Turning the shell toggle off ends the key at once, without a decision.
	f.apply("shell-off-b", "set-node-shell-node", b.Policy.Revision, NodeShellNodeChange{Node: "node-b", Shell: "off"}, state.Applied)
	b, _ = f.p.NodeShells(f.s)
	r, _ = b.NodeKey("node-b")
	if r.Active(b.Policy, 101) {
		t.Fatal("key active with the shell toggle off")
	}
	// The requester revokes without any approval; a new request may follow.
	nodeShellApply(t, f, alice, aliceKey, "revoke", "revoke-node-key", 0, NodeKeySelection{Node: "node-b", ID: "key-b"}, 102, state.Applied)
	b, _ = f.p.NodeShells(f.s)
	if r, _ = b.NodeKey("node-b"); r.ApprovalState(102) != ApprovalRevoked {
		t.Fatalf("revoked = %+v", r)
	}
}

func TestNodeKeyRefusesKeysWithOptionsOrGarbage(t *testing.T) {
	for _, k := range []string{"", "not a key", `command="x" ` + nodeKeyPublic(t, 1), nodeKeyPublic(t, 1) + "\nssh-ed25519 AAAA other"} {
		if _, _, ok := NormalizeNodeKey(k); ok {
			t.Fatalf("accepted %q", k)
		}
	}
	if public, print, ok := NormalizeNodeKey(nodeKeyPublic(t, 1)); !ok || strings.Contains(public, "laptop") || print == "" {
		t.Fatal(public, print, ok)
	}
}
