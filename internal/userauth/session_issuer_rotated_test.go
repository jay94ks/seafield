// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"crypto/ed25519"
	"errors"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/wallet"
)

func rotatedIssuerFixture(t *testing.T) (*CredentialStore, Client) {
	t.Helper()
	home := t.TempDir()
	password := []byte("wallet storage fixture password")
	disk, err := wallet.OpenDisk(home, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := disk.Init(password); err != nil {
		t.Fatal(err)
	}
	_ = disk.Close()
	store, err := OpenCredentials(home, password)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store, Client{Cluster: [32]byte{42}}
}

func issueFixture(t *testing.T, c Client, issuer, self *identity.Identity, id string) access.Session {
	t.Helper()
	now := time.Now().Unix()
	s := access.Session{Schema: 1, ID: id, Cluster: c.Cluster, User: "user-a", Credential: "key", AccountRevision: 1, Key: self.Public, Issuer: issuer.Public, IssuerEpoch: 1, IssuedAt: now, ExpiresAt: now + 600, Scopes: []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read}}}}
	s.Signature = ed25519.Sign(issuer.Private, access.SessionBytes(s))
	return s
}

func trusting(c Client, issuer *identity.Identity) Client {
	c.Peers = []sfcp.Peer{{ID: "node", Endpoint: "127.0.0.1:7443", Policy: sfcp.Policy{Key: sfcp.Identity(issuer.Public), Respond: true}}}
	return c
}

// The context's node rotated its key and was trusted again: the login its
// old key issued reads as expired, a new login replaces it, and logout
// closes it here without asking any node.
func TestLoginFromRotatedIssuerIsExpired(t *testing.T) {
	store, base := rotatedIssuerFixture(t)
	oldKey, _ := identity.Ephemeral()
	newKey, _ := identity.Ephemeral()
	self, _ := identity.Ephemeral()
	defer clear(oldKey.Private)
	defer clear(newKey.Private)
	defer clear(self.Private)
	before := trusting(base, oldKey)
	before.Self = self
	if err := store.activate(before, "alice", issueFixture(t, before, oldKey, self, "session-a")); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CloseStale(before, "alice"); !errors.Is(err, ErrPrivateState) {
		t.Fatal("a usable login closed locally", err)
	}
	after := trusting(base, newKey)
	if _, err := store.Load(after, "alice"); !errors.Is(err, ErrSessionExpired) {
		t.Fatal("login from a key no longer trusted", err)
	}
	if accounts, err := store.Accounts(after); err != nil || len(accounts) != 1 {
		t.Fatal("account list", accounts, err)
	}

	t.Run("login replaces it", func(t *testing.T) {
		fresh, _ := identity.Ephemeral()
		defer clear(fresh.Private)
		c := after
		c.Self = fresh
		if err := store.activate(c, "alice", issueFixture(t, c, newKey, fresh, "session-b")); err != nil {
			t.Fatal(err)
		}
		stored, err := store.Load(after, "alice")
		if err != nil || stored.Session.ID != "session-b" {
			t.Fatal("new login", stored.Session.ID, err)
		}
		clear(stored.Self.Private)
		// Trust the old key back for the next case.
		c = before
		c.Self = self
		if err := store.activate(c, "alice", issueFixture(t, c, oldKey, self, "session-c")); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("logout closes it locally", func(t *testing.T) {
		name, err := store.CloseStale(after, "")
		if err != nil || name != "alice" {
			t.Fatal("local logout", name, err)
		}
		if accounts, err := store.Accounts(after); err != nil || len(accounts) != 0 {
			t.Fatal("closed login still listed", accounts, err)
		}
		if _, err := store.Load(after, "alice"); err == nil {
			t.Fatal("closed login loaded")
		}
	})
}
