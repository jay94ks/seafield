// SPDX-License-Identifier: Apache-2.0

package nodeseal

import (
	"crypto/ed25519"
	"crypto/rand"
	"testing"
)

type holder struct {
	pub  [32]byte
	priv ed25519.PrivateKey
}

func newHolder(t *testing.T) holder {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return holder{pub: [32]byte(pub), priv: priv}
}

func nodes(hs ...holder) [][32]byte {
	var out [][32]byte
	for _, h := range hs {
		out = append(out, h.pub)
	}
	return out
}

func items(kind string, cands [][32]byte, ids ...string) []Needed {
	var out []Needed
	for i, id := range ids {
		out = append(out, Needed{Kind: kind, Entry: Entry{ID: id, Digest: [32]byte{byte(i + 1)}}, Candidates: cands})
	}
	return out
}

func receipt(h holder, cluster [32]byte, target, kind string, all []Needed, missing []string, at int64) HolderReceipt {
	return SignReceipt(HolderReceipt{Cluster: cluster, Target: target, Kind: kind, Set: Expected(all, h.pub, kind, missing), Missing: missing, At: at}, h.priv)
}

func TestHoldingSetIgnoresOrderAndSeesEveryChange(t *testing.T) {
	a, b := Entry{ID: "a", Digest: [32]byte{1}}, Entry{ID: "b", Digest: [32]byte{2}}
	if HoldingSet([]Entry{a, b}) != HoldingSet([]Entry{b, a}) {
		t.Fatal("order matters")
	}
	if HoldingSet([]Entry{a, b}) == HoldingSet([]Entry{a}) || HoldingSet([]Entry{a}) == HoldingSet([]Entry{{ID: "a", Digest: [32]byte{9}}}) {
		t.Fatal("a missing item or another payload digest was not seen")
	}
}

func TestPlannedRemovalNeedsEveryRemainingHolder(t *testing.T) {
	cluster := [32]byte{1}
	a, b, c := newHolder(t), newHolder(t), newHolder(t)
	all := items("vault-value", nodes(a, b, c), "x", "y")
	at := int64(1000)
	rec := func(h holder) HolderReceipt { return receipt(h, cluster, "gone", "vault-value", all, nil, at) }
	if r := Evaluate(cluster, "gone", at, all, []HolderReceipt{rec(a), rec(b), rec(c)}); !r.Planned() || !r.Forced() {
		t.Fatalf("all three hold everything: %+v", r)
	}
	if r := Evaluate(cluster, "gone", at, all, []HolderReceipt{rec(a), rec(b)}); r.Planned() || !r.Forced() || r.Under["vault-value"] != 2 {
		t.Fatalf("one receipt short of Floor(3): %+v", r)
	}
	if r := Evaluate(cluster, "gone", at, all, nil); r.Planned() || r.Forced() || r.Lost["vault-value"] != 2 {
		t.Fatalf("no receipts: %+v", r)
	}
}

func TestOneMissingItemDoesNotVoidTheRestOfAReceipt(t *testing.T) {
	cluster := [32]byte{1}
	a, b, c := newHolder(t), newHolder(t), newHolder(t)
	all := items("credential", nodes(a, b, c), "x", "y")
	at := int64(1000)
	// B lacks x and C lacks y: nothing is lost, each item is one under the floor.
	rs := []HolderReceipt{
		receipt(a, cluster, "gone", "credential", all, nil, at),
		receipt(b, cluster, "gone", "credential", all, []string{"x"}, at),
		receipt(c, cluster, "gone", "credential", all, []string{"y"}, at),
	}
	r := Evaluate(cluster, "gone", at, all, rs)
	if r.Planned() || !r.Forced() || r.Under["credential"] != 2 || len(r.Lost) != 0 {
		t.Fatalf("%+v", r)
	}
}

func TestTwoDeadOfFourCanStillBeForceRemoved(t *testing.T) {
	cluster := [32]byte{1}
	a, b, d := newHolder(t), newHolder(t), newHolder(t)
	at := int64(1000)
	// d and c are dead; removing c leaves a, b, d as candidates (Floor 3) and
	// only a and b can answer.
	all := items("provider", nodes(a, b, d), "k")
	rs := []HolderReceipt{receipt(a, cluster, "c", "provider", all, nil, at), receipt(b, cluster, "c", "provider", all, nil, at)}
	if r := Evaluate(cluster, "c", at, all, rs); r.Planned() || !r.Forced() {
		t.Fatalf("a planned removal must be refused, a forced one allowed: %+v", r)
	}
	// Then d goes: candidates a and b, Floor 2, both answer.
	all = items("provider", nodes(a, b), "k")
	rs = []HolderReceipt{receipt(a, cluster, "d", "provider", all, nil, at), receipt(b, cluster, "d", "provider", all, nil, at)}
	if r := Evaluate(cluster, "d", at, all, rs); !r.Planned() {
		t.Fatalf("%+v", r)
	}
}

func TestReceiptsThatDoNotCount(t *testing.T) {
	cluster := [32]byte{1}
	a, b := newHolder(t), newHolder(t)
	all := items("vault-value", nodes(a, b), "x")
	at := int64(1000)
	good := receipt(a, cluster, "gone", "vault-value", all, nil, at)
	cases := map[string]HolderReceipt{}
	forged := good
	forged.Target = "other"
	cases["forged target"] = forged
	cases["another target"] = receipt(a, cluster, "other", "vault-value", all, nil, at)
	cases["stale"] = receipt(a, cluster, "gone", "vault-value", all, nil, at-ReceiptWindow-1)
	cases["future"] = receipt(a, cluster, "gone", "vault-value", all, nil, at+ReceiptWindow+1)
	cases["another cluster"] = receipt(a, [32]byte{2}, "gone", "vault-value", all, nil, at)
	wrongSet := good
	wrongSet.Set = [32]byte{7}
	cases["a set that is not what it should hold"] = SignReceipt(wrongSet, a.priv)
	cases["another kind"] = receipt(a, cluster, "gone", "credential", items("credential", nodes(a, b), "x"), nil, at)
	bad := good
	bad.Sig = append([]byte(nil), good.Sig...)
	bad.Sig[0] ^= 1
	cases["bad signature"] = bad
	for name, r := range cases {
		if rep := Evaluate(cluster, "gone", at, all, []HolderReceipt{r}); rep.Lost["vault-value"] != 1 || rep.Under["vault-value"] != 1 {
			t.Fatalf("%s counted: %+v", name, rep)
		}
	}
	// A node that is no candidate of the item holds nothing for it.
	out := newHolder(t)
	if rep := Evaluate(cluster, "gone", at, all, []HolderReceipt{receipt(out, cluster, "gone", "vault-value", all, nil, at)}); rep.Lost["vault-value"] != 1 {
		t.Fatalf("a non-candidate counted: %+v", rep)
	}
	// Too long a missing list is no receipt.
	long := make([]string, MaxMissing+1)
	for i := range long {
		long[i] = string(rune('a'+i%26)) + string(rune('a'+i/26))
	}
	if r := SignReceipt(HolderReceipt{Cluster: cluster, Target: "gone", Kind: "vault-value", Missing: long, At: at}, a.priv); r.Verify() {
		t.Fatal("an oversized missing list verified")
	}
}
