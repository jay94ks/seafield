// SPDX-License-Identifier: Apache-2.0

package sigverify

import (
	"crypto/ed25519"
	"testing"
)

func TestSameResultAsEd25519(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	other, _, _ := ed25519.GenerateKey(nil)
	msg := []byte("record")
	sig := ed25519.Sign(priv, msg)
	bad := append([]byte(nil), sig...)
	bad[0] ^= 1
	c := newCache(4)
	cases := []struct {
		name     string
		pub      ed25519.PublicKey
		msg, sig []byte
	}{
		{"valid", pub, msg, sig},
		{"wrong message", pub, []byte("recorc"), sig},
		{"wrong key", other, msg, sig},
		{"wrong signature", pub, msg, bad},
		{"short signature", pub, msg, sig[:10]},
	}
	for round := 0; round < 3; round++ {
		for _, tc := range cases {
			if got, want := c.verify(tc.pub, tc.msg, tc.sig), ed25519.Verify(tc.pub, tc.msg, tc.sig); got != want {
				t.Fatalf("round %d %s: got %v want %v", round, tc.name, got, want)
			}
		}
	}
	if len(c.items) != 1 {
		t.Fatalf("only the success is remembered, got %d entries", len(c.items))
	}
	if c.hits != 2 {
		t.Fatalf("hits = %d, want 2", c.hits)
	}
}

func TestBadSignatureRejectedWithWarmCache(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	msg := []byte("record")
	sig := ed25519.Sign(priv, msg)
	c := newCache(4)
	if !c.verify(pub, msg, sig) {
		t.Fatal("valid signature rejected")
	}
	// Same key and message, a different signature; same key and signature,
	// a different message. Both must miss and fail.
	bad := append([]byte(nil), sig...)
	bad[63] ^= 0x80
	for i := 0; i < 3; i++ {
		if c.verify(pub, msg, bad) {
			t.Fatal("tampered signature accepted")
		}
		if c.verify(pub, append(msg, 0), sig) {
			t.Fatal("signature accepted for another message")
		}
	}
}

func TestBounded(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	c := newCache(3)
	msgs := [][]byte{[]byte("a"), []byte("b"), []byte("c"), []byte("d")}
	for _, m := range msgs {
		if !c.verify(pub, m, ed25519.Sign(priv, m)) {
			t.Fatal("valid signature rejected")
		}
	}
	if c.order.Len() != 3 || len(c.items) != 3 {
		t.Fatalf("cache holds %d/%d entries, want 3", c.order.Len(), len(c.items))
	}
	// "a" was evicted: verifying it again is a miss that still succeeds.
	before := c.miss
	if !c.verify(pub, msgs[0], ed25519.Sign(priv, msgs[0])) || c.miss != before+1 {
		t.Fatal("evicted entry should be verified again")
	}
}

func BenchmarkHit(b *testing.B) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	msg := make([]byte, 512)
	sig := ed25519.Sign(priv, msg)
	c := newCache(16)
	c.verify(pub, msg, sig)
	for b.Loop() {
		c.verify(pub, msg, sig)
	}
}

func BenchmarkEd25519(b *testing.B) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	msg := make([]byte, 512)
	sig := ed25519.Sign(priv, msg)
	for b.Loop() {
		ed25519.Verify(pub, msg, sig)
	}
}
