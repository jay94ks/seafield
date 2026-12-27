// SPDX-License-Identifier: Apache-2.0

package membership

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/config"
)

func lostFixture(t *testing.T) Directory {
	t.Helper()
	seed := sha256.Sum256([]byte("lost-genesis"))
	key := ed25519.NewKeyFromSeed(seed[:]).Public().(ed25519.PublicKey)
	d, err := New([32]byte{1}, config.Peer{ID: "node-a", Key: hex.EncodeToString(key), Endpoint: "127.0.0.1:44002", Voter: true})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func lostItem(kind string, i int, digest byte) LostSecret {
	return LostSecret{Kind: kind, ID: fmt.Sprintf("item-%04d", i), Digest: [32]byte{digest}}
}

// A mark counts for the digest it was made for only, survives the encoded form
// (snapshot, restore) and a later change of the directory, and a new digest
// ends it.
func TestLostMarkCountsForItsDigestOnly(t *testing.T) {
	d := lostFixture(t)
	marked := d.MarkLost([]LostSecret{lostItem("credential", 2, 1), lostItem("credential", 1, 1)})
	if marked.Revision != d.Revision {
		t.Fatal("marking advanced the revision: the entry that carries it does")
	}
	if !marked.IsLost("credential", "item-0001", [32]byte{1}) || marked.IsLost("credential", "item-0001", [32]byte{2}) || marked.IsLost("vault-value", "item-0001", [32]byte{1}) {
		t.Fatal("a mark counted for another digest or kind")
	}
	raw, err := marked.Encode()
	if err != nil {
		t.Fatal(err)
	}
	back, err := Decode(raw)
	if err != nil || !back.IsLost("credential", "item-0002", [32]byte{1}) {
		t.Fatalf("the mark did not survive the encoded form: %v", err)
	}
	cordoned, err := back.SetCordon("node-a", 0, true, []byte(`{"request":"cordon"}`))
	if err != nil || !cordoned.IsLost("credential", "item-0001", [32]byte{1}) {
		t.Fatalf("a later change dropped the mark: %v", err)
	}
	kept := cordoned.KeepLost(func(kind, id string, digest [32]byte) bool { return id == "item-0002" && digest == [32]byte{1} }, func(string) bool { return true })
	if kept.IsLost("credential", "item-0001", [32]byte{1}) || !kept.IsLost("credential", "item-0002", [32]byte{1}) || len(kept.Lost) != 1 {
		t.Fatalf("clean-up kept the wrong marks: %+v", kept.Lost)
	}
	if len(cordoned.Lost) != 2 {
		t.Fatal("clean-up changed the directory it was called on")
	}
}

// Past the bound the list collapses to one entry per kind: marking never
// refuses, a reader of that kind answers lost, and the entry goes with the last
// item of its kind.
func TestLostMarksCollapsePerKindPastTheBound(t *testing.T) {
	d := lostFixture(t)
	var items []LostSecret
	for i := range MaxLostSecrets + 1 {
		items = append(items, lostItem("credential", i, 1))
	}
	items = append(items, lostItem("vault-value", 0, 1))
	marked := d.MarkLost(items)
	if len(marked.Lost) != 0 || len(marked.LostKinds) != 2 || marked.Validate() != nil {
		t.Fatalf("not collapsed: %d items, %+v, %v", len(marked.Lost), marked.LostKinds, marked.Validate())
	}
	if marked.LostKinds[0].Kind != "credential" || marked.LostKinds[0].Count != MaxLostSecrets+1 {
		t.Fatalf("the count of the kind is wrong: %+v", marked.LostKinds)
	}
	if !marked.IsLost("credential", "any", [32]byte{9}) || marked.IsLost("provider", "any", [32]byte{9}) {
		t.Fatal("a kind entry answered for the wrong kind")
	}
	raw, err := marked.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if back, err := Decode(raw); err != nil || len(back.LostKinds) != 2 {
		t.Fatalf("the kind entries did not survive the encoded form: %v", err)
	}
	gone := marked.KeepLost(func(string, string, [32]byte) bool { return false }, func(kind string) bool { return kind == "vault-value" })
	if len(gone.LostKinds) != 1 || gone.LostKinds[0].Kind != "vault-value" {
		t.Fatalf("an empty kind kept its entry: %+v", gone.LostKinds)
	}
	// A later mark joins what is there.
	more := marked.MarkLost([]LostSecret{lostItem("credential", 5000, 1)})
	if more.LostKinds[0].Count != MaxLostSecrets+2 {
		t.Fatalf("a later mark was not counted: %+v", more.LostKinds)
	}
}

// A directory with an unsorted or oversized list is refused when decoded.
func TestLostListIsValidated(t *testing.T) {
	d := lostFixture(t)
	bad := d
	bad.Lost = []LostSecret{lostItem("credential", 2, 1), lostItem("credential", 1, 1)}
	if bad.Validate() == nil {
		t.Fatal("an unsorted list was accepted")
	}
	bad.Lost = nil
	bad.LostKinds = []LostKind{{Kind: "credential", Count: 0}}
	if bad.Validate() == nil {
		t.Fatal("an empty count was accepted")
	}
}

// An identity rotation (and the entries around it) carries the marks along.
func TestLostMarksSurviveAnIdentityRotation(t *testing.T) {
	d, _, old := runtimeMembers(t)
	d = d.MarkLost([]LostSecret{lostItem("credential", 1, 1)})
	entry, _ := d.Entry("b")
	next := ed25519.NewKeyFromSeed(sha256Seed("lost-rotation"))
	proof := lifecycle.IdentityProof{Schema: 1, Cluster: d.Cluster, Node: "b", Operation: "replace-b", Old: memberKey(old), New: memberKey(next), Prepared: [32]byte{1}}
	proof.OldSignature = ed25519.Sign(old, lifecycle.IdentityProofBytes(proof))
	proof.NewSignature = ed25519.Sign(next, lifecycle.IdentityProofBytes(proof))
	n, err := d.BeginIdentityRotation("b", "replace-b", entry.Revision, 20, json.RawMessage(`{"original":"replace-b"}`))
	d = checked(t, n, err)
	n, err = d.PrepareIdentityRotation("b", "replace-b", proof)
	d = checked(t, n, err)
	n, err = d.ActivateIdentityRotation("b", "replace-b", 22)
	d = checked(t, n, err)
	if !d.IsLost("credential", "item-0001", [32]byte{1}) {
		t.Fatal("the rotation dropped the mark")
	}
	raw, err := d.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if back, err := Decode(raw); err != nil || !back.IsLost("credential", "item-0001", [32]byte{1}) {
		t.Fatalf("the mark did not survive the encoded rotated directory: %v", err)
	}
}

func sha256Seed(s string) []byte {
	h := sha256.Sum256([]byte(s))
	return h[:]
}

// An id too long to list never makes the directory unencodable: it is counted
// in its kind, so a dead node can always be removed.
func TestLostLongIDStandsInItsKind(t *testing.T) {
	d := lostFixture(t)
	long := LostSecret{Kind: "vault-value", ID: string(make([]byte, 300)), Digest: [32]byte{1}}
	marked := d.MarkLost([]LostSecret{long, lostItem("vault-value", 1, 1), lostItem("credential", 1, 1)})
	if marked.Validate() != nil {
		t.Fatal("a long id broke the directory", marked.Validate())
	}
	if _, err := marked.Encode(); err != nil {
		t.Fatal(err)
	}
	if len(marked.LostKinds) != 1 || marked.LostKinds[0].Kind != "vault-value" || len(marked.Lost) != 1 || marked.Lost[0].Kind != "credential" {
		t.Fatalf("lists: %+v %+v", marked.Lost, marked.LostKinds)
	}
	if !marked.IsLost("vault-value", "anything", [32]byte{2}) {
		t.Fatal("the kind did not answer for its long item")
	}
}
