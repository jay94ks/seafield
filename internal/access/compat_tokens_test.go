// SPDX-License-Identifier: Apache-2.0

package access

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"testing"
)

func tokenDigest(seed string) string {
	d := sha256.Sum256([]byte(seed))
	return hex.EncodeToString(d[:])
}

func compatToken(id string, purposes []string, tenants ...string) Credential {
	return Credential{ID: id, Method: CompatToken, Enabled: true, TokenFormat: CompatTokenBearer, TokenDigest: tokenDigest(id), Purposes: purposes, Tenants: tenants}
}

func addToken(c Catalog, actor, user string, at int64, v Credential) (Catalog, error) {
	u, _ := c.User(user)
	return c.AddCompatToken(actor, u.Revision, at, CompatTokenChange{User: user, Credential: v})
}

// Compat tokens: the account itself or a system administrator adds one
// (an automation account too); its scope follows the account; ID and
// digest are new; at most MaxCompatTokens, refused with a typed error;
// only the digest is kept and it is found in constant time; a token moves
// only its own revision; delete and tenant retirement treat it as a compat
// password; it never comes with an account's creation.
func TestCompatTokenAddLookupLimitAndDelete(t *testing.T) {
	c := compatCatalog(t)
	if _, err := addToken(retireCatalog(t), "alice", "alice", 100, compatToken("ci", []string{"registry"}, "first")); err == nil {
		t.Fatal("added without credential revisions")
	}
	c = noErr(addToken(c, "alice", "alice", 100, compatToken("ci", []string{"registry"}, "first")))
	u := mustUser(t, c, "alice")
	v, ok := u.CompatTokenByDigest(tokenDigest("ci"))
	if !ok || v.ID != "ci" || v.Revision != c.Revision() || u.AuthRevision == u.Revision {
		t.Fatal("lookup or revision", v, u.AuthRevision, u.Revision)
	}
	if _, ok = u.CompatTokenByDigest(tokenDigest("other")); ok {
		t.Fatal("unknown digest found")
	}
	if _, _, err := c.CompatCredential("alice", "ci", v.Revision, "registry", 100); err != nil {
		t.Fatal("token not usable", err)
	}
	// Tokens may share purposes.
	c = noErr(addToken(c, "alice", "alice", 100, compatToken("ci2", []string{"registry"}, "first", "second")))
	bad := []struct {
		name  string
		actor string
		user  string
		v     Credential
		want  error
	}{
		{"same id", "alice", "alice", compatToken("ci", []string{"s3"}, "first"), ErrConflict},
		{"same digest", "alice", "alice", func() Credential {
			v := compatToken("ci3", []string{"s3"}, "first")
			v.TokenDigest = tokenDigest("ci")
			return v
		}(), ErrConflict},
		{"other account", "alice", "viewer", compatToken("x", []string{"registry"}, "first"), ErrDenied},
		{"not a member", "alice", "alice", compatToken("x", []string{"registry"}, "third"), ErrDenied},
		{"cluster without admin", "alice", "alice", func() Credential { v := compatToken("x", []string{"registry"}); v.Cluster = true; return v }(), ErrDenied},
		{"unknown format", "alice", "alice", func() Credential {
			v := compatToken("x", []string{"registry"}, "first")
			v.TokenFormat = "pair"
			return v
		}(), ErrInvalid},
		{"upper-case digest", "alice", "alice", func() Credential {
			v := compatToken("x", []string{"registry"}, "first")
			v.TokenDigest = fmt.Sprintf("%X", sha256.Sum256([]byte("x")))
			return v
		}(), ErrInvalid},
		{"expired", "alice", "alice", func() Credential { v := compatToken("x", []string{"registry"}, "first"); v.ExpiresAt = 100; return v }(), ErrInvalid},
		{"verifier", "alice", "alice", func() Credential { v := compatToken("x", []string{"registry"}, "first"); v.VerifierRef = "r"; return v }(), ErrInvalid},
		{"password method", "alice", "alice", func() Credential {
			v := compatToken("x", []string{"registry"}, "first")
			v.Method = CompatPassword
			return v
		}(), ErrInvalid},
	}
	for _, b := range bad {
		if _, err := addToken(c, b.actor, b.user, 100, b.v); !errors.Is(err, b.want) {
			t.Fatal(b.name, err)
		}
	}
	// A system administrator adds one to an automation account.
	robot := user("robot", false)
	robot.AutomationOnly = true
	c = put(t, c, "admin", robot)
	c = member(t, c, "first", "robot", Viewer, true)
	c = noErr(addToken(c, "admin", "robot", 100, compatToken("deploy", []string{"registry"}, "first")))
	if _, ok := mustUser(t, c, "robot").CompatTokenByDigest(tokenDigest("deploy")); !ok {
		t.Fatal("automation token")
	}
	// The limit.
	full := c
	for i := 2; i < MaxCompatTokens; i++ {
		full = noErr(addToken(full, "alice", "alice", 100, compatToken(fmt.Sprintf("t%d", i), []string{"registry"}, "first")))
	}
	if len(mustUser(t, full, "alice").CompatTokens()) != MaxCompatTokens {
		t.Fatal("count")
	}
	if _, err := addToken(full, "alice", "alice", 100, compatToken("over", []string{"registry"}, "first")); !errors.Is(err, ErrCompatTokensFull) {
		t.Fatal("over the limit", err)
	}
	// Delete and the snapshot.
	n := noErr(c.DeleteCompatCredential("alice", mustUser(t, c, "alice").Revision, CompatCredentialDelete{User: "alice", Credential: "ci"}))
	if _, ok := mustUser(t, n, "alice").CompatTokenByDigest(tokenDigest("ci")); ok {
		t.Fatal("deleted token found")
	}
	raw, err := c.Encode()
	if err != nil {
		t.Fatal(err)
	}
	restored, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := mustUser(t, restored, "alice").CompatTokenByDigest(tokenDigest("ci")); !ok || v.TokenFormat != CompatTokenBearer {
		t.Fatal("restore", v)
	}
	// The public view shows the format, never the digest.
	for _, p := range PublicUserOf(mustUser(t, c, "alice")).Credentials {
		if p.ID == "ci" && p.TokenFormat != CompatTokenBearer {
			t.Fatal("public view", p)
		}
	}
	// A new account never brings a compat token.
	fresh := user("newcomer", false)
	fresh.Credentials = append(fresh.Credentials, compatToken("ci", []string{"registry"}, "first"))
	if _, err = c.PutUser("admin", 0, fresh); !errors.Is(err, ErrInvalid) {
		t.Fatal("put-user brought a token", err)
	}
}

// Token fields only on a token.
func TestCompatTokenFieldsOnlyOnTokens(t *testing.T) {
	c := compatCatalog(t)
	u := mustUser(t, c, "alice")
	u.Credentials[0].TokenDigest = tokenDigest("x")
	u.Revision = 0
	if validUser(u) {
		t.Fatal("a key with a token digest")
	}
}
