// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/ed25519"
	"os"
	"path/filepath"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cli"
	"github.com/jay94ks/seafield/internal/credentials"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/userauth"
)

func TestReadCurrentPasswordFile(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "pw")
	if err := os.WriteFile(good, []byte("current-secret\r\nsecond line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := readCurrentPassword(&cli.Context{}, &globals{}, good)
	if err != nil || string(got) != "current-secret" {
		t.Fatalf("%q %v", got, err)
	}
	empty := filepath.Join(dir, "empty")
	_ = os.WriteFile(empty, []byte("\n"), 0o600)
	if _, err = readCurrentPassword(&cli.Context{}, &globals{}, empty); err == nil {
		t.Fatal("an empty file accepted")
	}
	if _, err = readCurrentPassword(&cli.Context{}, &globals{}, filepath.Join(dir, "missing")); err == nil {
		t.Fatal("a missing file accepted")
	}
}

func TestProveSelfPasswordNeedsTheLoginKey(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	me := access.PublicUser{ID: "u-a", Username: "a", Credentials: []access.PublicCredential{{ID: "k1", Method: access.PrivateKey, PublicKey: [32]byte(pub), Enabled: true}}}
	r := credentials.InitialRequest{Cluster: [32]byte{1}, User: "u-a", Credential: "password-20261215090000", ExpectedUserRevision: 4}
	s := &session{Client: userauth.Client{Self: &identity.Identity{Private: priv}}}
	s.Stored.Session.Credential = "k1"
	if err := proveSelfPassword(s, me, &r); err != nil {
		t.Fatal(err)
	}
	if !ed25519.Verify(pub, access.SelfPasswordProofBytes(r.Cluster, r.User, r.ExpectedUserRevision, r.Credential, r.Key, r.Challenge), r.Proof) {
		t.Fatal("the proof does not verify")
	}
	// A session opened by another credential or another key cannot prove.
	s.Stored.Session.Credential = "other"
	if proveSelfPassword(s, me, &credentials.InitialRequest{}) == nil {
		t.Fatal("a session of another credential proved")
	}
	_, other, _ := ed25519.GenerateKey(nil)
	s = &session{Client: userauth.Client{Self: &identity.Identity{Private: other}}}
	s.Stored.Session.Credential = "k1"
	if proveSelfPassword(s, me, &credentials.InitialRequest{}) == nil {
		t.Fatal("another key proved")
	}
}
