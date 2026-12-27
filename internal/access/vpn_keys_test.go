// SPDX-License-Identifier: Apache-2.0

package access

import (
	"errors"
	"testing"
)

func vpnKey(id string, seed byte) Credential {
	var k [32]byte
	k[0], k[31] = seed, 1
	return Credential{ID: id, Method: VPNKey, Enabled: true, PublicKey: k, Label: "laptop"}
}

func addVPN(c Catalog, actor, user string, at int64, v Credential) (Catalog, error) {
	u, _ := c.User(user)
	return c.AddVPNKey(actor, u.Revision, at, VPNKeyChange{User: user, Credential: v})
}

// A VPN key: the account itself or a system administrator adds one; the key
// is never zero and never shared by two keys of any accounts; at most
// MaxVPNKeys; it is no login method, moves only its own revision, never comes
// with an account's creation, and revoking removes it.
func TestVPNKeyAddLookupLimitAndRevoke(t *testing.T) {
	c := compatCatalog(t)
	if _, err := addVPN(retireCatalog(t), "alice", "alice", 100, vpnKey("laptop", 1)); err == nil {
		t.Fatal("added without credential revisions")
	}
	c = noErr(addVPN(c, "alice", "alice", 100, vpnKey("laptop", 1)))
	u := mustUser(t, c, "alice")
	v := u.VPNKeys()
	if len(v) != 1 || v[0].ID != "laptop" || v[0].Revision != c.Revision() || u.AuthRevision == u.Revision {
		t.Fatalf("keys=%+v auth=%d rev=%d", v, u.AuthRevision, u.Revision)
	}
	if o, found, ok := c.VPNKeyOwner(v[0].PublicKey); !ok || o.ID != "alice" || found.ID != "laptop" {
		t.Fatal("owner lookup", o.ID, found.ID, ok)
	}
	if _, _, ok := c.VPNKeyOwner([32]byte{9}); ok {
		t.Fatal("unknown key found")
	}
	soon := vpnKey("phone", 2)
	soon.ExpiresAt = 50
	expired := vpnKey("tablet", 3)
	expired.ExpiresAt = 99
	zero := vpnKey("zero", 4)
	zero.PublicKey = [32]byte{}
	scoped := vpnKey("scoped", 5)
	scoped.Tenants = []string{"first"}
	bad := []struct {
		name  string
		actor string
		user  string
		v     Credential
		want  error
	}{
		{"same id", "alice", "alice", vpnKey("laptop", 6), ErrConflict},
		{"same key, same account", "alice", "alice", vpnKey("other", 1), ErrVPNKeyTaken},
		{"same key, other account", "viewer", "viewer", vpnKey("mine", 1), ErrVPNKeyTaken},
		{"zero key", "alice", "alice", zero, ErrInvalid},
		{"already expired", "alice", "alice", expired, ErrInvalid},
		{"a scope belongs to compat credentials", "alice", "alice", scoped, ErrInvalid},
		{"somebody else's account", "viewer", "alice", vpnKey("x", 7), ErrDenied},
		{"unknown account", "admin", "nobody", vpnKey("x", 8), ErrDenied},
	}
	for _, tc := range bad {
		if _, err := addVPN(c, tc.actor, tc.user, 100, tc.v); !errors.Is(err, tc.want) {
			t.Fatalf("%s: err = %v, want %v", tc.name, err, tc.want)
		}
	}
	// An administrator may add one for an account; a key may expire later.
	later := vpnKey("tablet", 3)
	later.ExpiresAt = 1000
	c = noErr(addVPN(c, "admin", "viewer", 100, later))
	for i := 2; i <= MaxVPNKeys; i++ {
		c = noErr(addVPN(c, "alice", "alice", 100, vpnKey("k"+string(rune('a'+i)), byte(20+i))))
	}
	if _, err := addVPN(c, "alice", "alice", 100, vpnKey("one-too-many", 99)); !errors.Is(err, ErrVPNKeysFull) {
		t.Fatalf("the %dth key: %v", MaxVPNKeys+1, err)
	}
	// Revoke: the account itself, not another account; a missing or non-VPN
	// credential is refused.
	d := func(actor, user, id string) error {
		u, _ := c.User(user)
		_, err := c.DeleteVPNKey(actor, u.Revision, VPNKeyDelete{User: user, Credential: id})
		return err
	}
	if !errors.Is(d("viewer", "alice", "laptop"), ErrDenied) || !errors.Is(d("alice", "alice", "missing"), ErrInvalid) {
		t.Fatal("revoke checks")
	}
	au, _ := c.User("alice")
	n, err := c.DeleteVPNKey("alice", au.Revision, VPNKeyDelete{User: "alice", Credential: "laptop"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok := n.VPNKeyOwner(v[0].PublicKey); ok {
		t.Fatal("a revoked key is still found")
	}
	// The key can be registered again after revoking.
	if _, err := addVPN(n, "alice", "alice", 100, vpnKey("again", 1)); err != nil {
		t.Fatal(err)
	}
}

// A VPN key is no login method: an account whose only method is a VPN key
// still counts as having none, and a new account cannot bring one.
func TestVPNKeyIsNoLoginMethodAndNeverComesWithAnAccount(t *testing.T) {
	c := compatCatalog(t)
	u := user("carol", false)
	if _, err := c.PutUser("admin", 0, u); err != nil {
		t.Fatalf("the plain account is refused too, so this proves nothing: %v", err)
	}
	u.Credentials = append(u.Credentials, vpnKey("laptop", 1))
	if _, err := c.PutUser("admin", 0, u); err == nil {
		t.Fatal("an account was created with a VPN key")
	}
	admin := mustUser(t, c, "admin")
	for _, m := range admin.Credentials {
		if m.Method == VPNKey {
			t.Fatal("the fixture admin holds a VPN key")
		}
	}
}

// A VPN key is no way to log in: the last private key of an account that
// also holds one cannot be turned off.
func TestVPNKeyIsNotWhatIsLeftToLogInWith(t *testing.T) {
	login := func(id string, seed byte) Credential {
		return Credential{ID: id, Method: PrivateKey, PublicKey: [32]byte{seed, 2}, Enabled: true}
	}
	u := User{ID: "person", Username: "person", Enabled: true, Credentials: []Credential{login("only", 1), vpnKey("vpn", 3)}}
	if _, err := u.WithPrivateKeyDisabled("only"); err == nil {
		t.Fatal("the account was left with a VPN key only")
	}
	u.Credentials = append(u.Credentials, login("second", 4))
	if _, err := u.WithPrivateKeyDisabled("only"); err != nil {
		t.Fatal(err)
	}
}
