// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/ed25519"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// credentialRevisionsRun adds and disables a second credential of the
// manager. Entries name no feature: per-credential revisions are the 0.1.0
// baseline, turned on by the first catalog entry.
func credentialRevisionsRun(t *testing.T) (*nodeStorageFixture, []byte) {
	t.Helper()
	f := newNodeStorageFixture(t)
	u, _ := f.users.User("manager")
	second := [32]byte(ed25519.NewKeyFromSeed(bytes.Repeat([]byte{120}, 32)).Public().(ed25519.PublicKey))
	f.apply("admin", "add-credential", u.Revision, access.CredentialAddition{User: "manager", Credential: access.CredentialKey{ID: "second", Method: access.PrivateKey, PublicKey: second}}, state.Applied)
	c, err := f.p.Catalog(f.s)
	if err != nil {
		t.Fatal(err)
	}
	if !c.CredentialRevisions() || !c.RecoveryCards() {
		t.Fatal("a catalog entry left the baseline off", c.CredentialRevisions(), c.RecoveryCards())
	}
	u, _ = c.User("manager")
	f.apply("admin", "disable-credential", u.Revision, access.CredentialDisable{User: "manager", Credential: "second"}, state.Applied)
	c, err = f.p.Catalog(f.s)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := c.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return f, raw
}

func TestCatalogEntryTurnsCredentialRevisionsOn(t *testing.T) {
	f, raw := credentialRevisionsRun(t)
	c, _ := f.p.Catalog(f.s)
	issuer := access.Issuer{Key: f.sessions["manager"].Issuer, Epoch: 1, Enabled: true}
	// The manager's session was issued before the first catalog entry; two
	// changes to another of its credentials did not end it.
	if err := c.VerifySession(f.sessions["manager"], f.p.Cluster, issuer, 10); err != nil {
		t.Fatal("a credential change ended another credential's session", err)
	}
	if f.s.Object(state.FeaturesUsedKey).Present {
		t.Fatal("a baseline entry wrote features-used")
	}
	// Replaying the same entries from the same state gives the same catalog.
	_, again := credentialRevisionsRun(t)
	if !bytes.Equal(raw, again) {
		t.Fatal("replay diverged")
	}
}
