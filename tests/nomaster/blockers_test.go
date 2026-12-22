// SPDX-License-Identifier: Apache-2.0

package nomaster

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/credentials"
	"github.com/jay94ks/seafield/internal/nodeseal"
	"github.com/jay94ks/seafield/internal/vps"
)

// The release blockers of per-node sealing (tech lead 2026-12-22). Each is a
// named skip until its step lands; the step deletes the skip and the test then
// holds. A 0.2.0 build is not cut while any of them is skipped.

// Every kind of secret opens again after a cluster backup is restored on a
// fresh cluster: certificate keys, vault values, verifiers, user credentials,
// provider keys, volume archive keys.
func TestRestoreOpensEveryKind(t *testing.T) {
	t.Skip("per-node sealing step 5: the backup is sealed to the admin key and carries each data key; until then the kinds that left the master cannot be opened after a restore")
}

// Raft keeps id, revision, digest and key ID of a secret, never its ciphertext:
// the sealed payload of a credential record and of a provider account lives in
// the voters' local stores with the boxes of their data keys.
func TestRaftHoldsNoSecretCiphertext(t *testing.T) {
	// The record types: a byte-string field a record could carry its payload
	// in must be kept out of the encoding. Only signatures stay.
	for _, typ := range []reflect.Type{reflect.TypeOf(credentials.BuiltinRecord{}), reflect.TypeOf(vps.SealedCredential{})} {
		for i := range typ.NumField() {
			f := typ.Field(i)
			if f.Type.Kind() == reflect.Slice && f.Type.Elem().Kind() == reflect.Uint8 && f.Name != "Sig" && !strings.HasPrefix(f.Tag.Get("json"), "-") {
				t.Fatalf("%s.%s is a byte string that Raft would store", typ.Name(), f.Name)
			}
		}
	}
	// And the real thing: seal with canary material, encode the records the
	// way Raft stores them, and look for the canary or any ciphertext.
	canary := []byte("canary-secret-8c1f0d4e")
	key := bytes.Repeat([]byte{7}, 32)
	cluster := [32]byte{1}
	ref := "vault/builtin/system/credentials/u/c@1"
	rec := credentials.BuiltinRecord{Schema: 1, Cluster: cluster, ID: credentials.BuiltinID(ref), Reference: ref, Receipt: strings.Repeat("a", 64), User: "u", Credential: "c", Method: access.Password, At: 5, Sealer: [32]byte{2}}
	sealed, err := credentials.SealBuiltin(key, rec, canary)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(sealed)
	if bytes.Contains(raw, canary) || bytes.Contains(raw, sealed.Sealed[:16]) || !strings.Contains(string(raw), "Digest") {
		t.Fatalf("a credential record carries its payload: %s", raw)
	}
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	vkey, _ := vps.NewKey()
	acct, err := vps.Seal(cluster, "acct", "req", vps.Credential{AccessKey: string(canary), SecretKey: "s"}, vkey, priv)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = json.Marshal(acct)
	if bytes.Contains(raw, canary) || bytes.Contains(raw, acct.Box[:16]) || len(acct.Box) == 0 {
		t.Fatalf("a provider account carries its payload: %s", raw)
	}
	var back vps.SealedCredential
	if json.Unmarshal(raw, &back) != nil || back.Validate() != nil || back.ValidPayload() {
		t.Fatal("the stored form must verify without the payload and must not claim it")
	}
}

// Removing a member carries fresh signed holder receipts and is refused when
// it would leave an item under the holder floor. The reducer's own cases are in
// internal/cluster/control (TestVoterRemovalNeedsHolderReceipts); this is the
// release gate: with no receipts a voter that holds secrets cannot leave, a
// dead one can once some live node holds each secret, and a total loss needs the
// admin to accept exactly it.
func TestMemberRemovalNeedsHolderReceipts(t *testing.T) {
	cluster := [32]byte{1}
	var holders [][32]byte
	var keys []ed25519.PrivateKey
	for range 3 {
		pub, priv, _ := ed25519.GenerateKey(rand.Reader)
		holders = append(holders, [32]byte(pub))
		keys = append(keys, priv)
	}
	items := []nodeseal.Needed{{Kind: "credential", Entry: nodeseal.Entry{ID: "x", Digest: [32]byte{1}}, Candidates: holders}}
	at := int64(1000)
	receipt := func(i int) nodeseal.HolderReceipt {
		return nodeseal.SignReceipt(nodeseal.HolderReceipt{Cluster: cluster, Target: "gone", Kind: "credential", Set: nodeseal.Expected(items, holders[i], "credential", nil), At: at}, keys[i])
	}
	if r := nodeseal.Evaluate(cluster, "gone", at, items, nil); r.Planned() || r.Forced() {
		t.Fatalf("a removal without receipts: %+v", r)
	}
	if r := nodeseal.Evaluate(cluster, "gone", at, items, []nodeseal.HolderReceipt{receipt(0)}); r.Planned() || !r.Forced() {
		t.Fatalf("one live holder: a planned removal is refused, a forced one allowed: %+v", r)
	}
	if r := nodeseal.Evaluate(cluster, "gone", at, items, []nodeseal.HolderReceipt{receipt(0), receipt(1), receipt(2)}); !r.Planned() {
		t.Fatalf("every holder answered: %+v", r)
	}
}
