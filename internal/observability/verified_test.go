// SPDX-License-Identifier: Apache-2.0

package observability

import (
	"crypto/ed25519"
	"testing"
)

// A report that verified stays valid on repeat; any change to the body or
// the signature is verified again and refused.
func TestValidRemembersOnlyExactVerifiedReports(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	r := Report{Kind: "node-observation", Schema: 1, Cluster: [32]byte{1}, Node: "node-a", Key: [32]byte(pub), Index: 5, At: 1000,
		DNSUpstream: &DNSUpstream{Sequence: 1, ChangedAt: 900}}
	r.Signature = ed25519.Sign(priv, SigningBytes(r))
	for i := 0; i < 3; i++ {
		if !r.Valid() {
			t.Fatalf("read %d refused", i)
		}
	}
	changed := r
	changed.Index = 6
	if changed.Valid() {
		t.Fatal("a changed body passed on the old verification")
	}
	forged := r
	forged.Signature = append([]byte(nil), r.Signature...)
	forged.Signature[0] ^= 1
	if forged.Valid() {
		t.Fatal("a changed signature passed on the old verification")
	}
	if !r.Valid() {
		t.Fatal("the original stopped being valid")
	}
}
