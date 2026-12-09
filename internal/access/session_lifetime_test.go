// SPDX-License-Identifier: Apache-2.0

package access

import (
	"crypto/ed25519"
	"errors"
	"testing"
)

func TestSessionLifetimeCutsTheAskedLength(t *testing.T) {
	for asked, want := range map[int64]int64{0: 3600, 1: 60, 59: 60, 60: 60, 300: 300, 1800: 1800, 3600: 3600, 7200: 3600} {
		if got := SessionLifetime(asked); got != want {
			t.Fatal(asked, got, want)
		}
	}
}

func TestKeyProofRefusalSaysWhyOnlyAfterTheSignature(t *testing.T) {
	public, private := signingKey(5)
	u := user("alice", false)
	u.Credentials = []Credential{{ID: "key", Method: PrivateKey, PublicKey: public, Enabled: true}}
	c := put(t, enrolled(t), "admin", u)
	proof := KeyProof{Schema: 1, Cluster: key(1), User: "alice", Username: "alice", Credential: "key", Challenge: key(2), SessionKey: key(3), Deadline: 200}
	signed := proof
	signed.Signature = ed25519.Sign(private, KeyProofBytes(proof))
	if err := c.VerifyKeyProof(signed, key(1), key(2), 100); err != nil {
		t.Fatal("proof", err)
	}
	locked := mustUser(t, c, "alice")
	locked.Enabled = false
	off := put(t, c, "admin", locked)
	if err := off.VerifyKeyProof(signed, key(1), key(2), 100); !errors.Is(err, ErrUserDisabled) || !errors.Is(err, ErrDenied) {
		t.Fatal("turned-off account", err)
	}
	keyOff := mustUser(t, c, "alice")
	keyOff.Credentials[0].Enabled = false
	off = put(t, c, "admin", keyOff)
	if err := off.VerifyKeyProof(signed, key(1), key(2), 100); !errors.Is(err, ErrCredentialSuspended) {
		t.Fatal("turned-off key", err)
	}
	_, stranger := signingKey(6)
	forged := proof
	forged.Signature = ed25519.Sign(stranger, KeyProofBytes(proof))
	if err := off.VerifyKeyProof(forged, key(1), key(2), 100); err != ErrDenied {
		t.Fatal("a wrong key told why", err)
	}
}

func TestRenewLimitKeepsTheFirstLoginAndTheTokenExpiry(t *testing.T) {
	for _, c := range []struct {
		s    Session
		want int64
	}{
		{Session{IssuedAt: 1000}, 1000 + DefaultRefreshSeconds},
		{Session{IssuedAt: 5000, AuthAt: 1000}, 1000 + DefaultRefreshSeconds},
		{Session{IssuedAt: 5000, AuthAt: 1000, CredentialExpiresAt: 9000}, 9000},
		{Session{IssuedAt: 5000, AuthAt: 1000, CredentialExpiresAt: 1 << 40}, 1000 + DefaultRefreshSeconds},
	} {
		if got := RenewLimit(c.s, DefaultRefreshSeconds); got != c.want {
			t.Fatal(c.s, got, c.want)
		}
	}
}
