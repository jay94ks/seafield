// SPDX-License-Identifier: Apache-2.0

package control

import (
	"fmt"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/credentials"
)

// tokensOn is what a 0.1.0 entry names for compat tokens: nothing
// (baseline).
var tokensOn = buildinfo.Features{}

func newToken(t *testing.T, id string) ([]byte, access.Credential) {
	t.Helper()
	token, digest, err := credentials.NewCompatToken()
	if err != nil {
		t.Fatal(err)
	}
	return token, access.Credential{ID: id, Method: access.CompatToken, Enabled: true, TokenFormat: access.CompatTokenBearer, TokenDigest: digest, Purposes: []string{"registry"}, Tenants: []string{"tenant"}}
}

// add-compat-token through the reducer: by the account itself or a system
// administrator, a typed refusal at the limit; the
// stored token is found by the presented secret's digest and opens the
// registry as a compat password does.
func TestCompatTokenEntriesAndRegistryRule(t *testing.T) {
	f := newNodeStorageFixture(t)
	compatSession(f)
	c, _ := f.p.Catalog(f.s)
	u, _ := c.User("manager")
	token, v := newToken(t, "ci")
	for _, action := range []string{AddCompatTokenAction, "put-user"} {
		if got, err := f.p.CommandFeatures(UserOperation{Change: Change{Action: action}}, f.s, buildinfo.Own); err != nil || !got.Empty() {
			t.Fatal(action, "names a baseline feature", got, err)
		}
	}
	f.features = tokensOn
	f.apply("manager", AddCompatTokenAction, u.Revision, access.CompatTokenChange{User: "manager", Credential: v}, state.Applied)
	c, _ = f.p.Catalog(f.s)
	u, _ = c.User("manager")
	digest, _ := credentials.CompatTokenDigest(token)
	stored, ok := u.CompatTokenByDigest(digest)
	if !ok || stored.ID != "ci" {
		t.Fatal("token not found by its secret")
	}
	for _, action := range []string{"login", "pull", "push"} {
		if f.p.CompatRegistryAllowed(c, "manager", "ci", stored.Revision, "tenant", "node-a", action, 10) != nil {
			t.Fatal("registry", action)
		}
	}
	if f.p.CompatRegistryAllowed(c, "manager", "ci", stored.Revision, "other", "node-a", "pull", 10) == nil {
		t.Fatal("a tenant outside the scope")
	}
	// An administrator adds one to another account.
	_, admin := newToken(t, "by-admin")
	f.apply("admin", AddCompatTokenAction, u.Revision, access.CompatTokenChange{User: "manager", Credential: admin}, state.Applied)
	// Up to the limit, then a typed refusal.
	for i := 2; i < access.MaxCompatTokens; i++ {
		c, _ = f.p.Catalog(f.s)
		u, _ = c.User("manager")
		_, more := newToken(t, fmt.Sprintf("t%d", i))
		f.apply("manager", AddCompatTokenAction, u.Revision, access.CompatTokenChange{User: "manager", Credential: more}, state.Applied)
	}
	c, _ = f.p.Catalog(f.s)
	u, _ = c.User("manager")
	_, over := newToken(t, "over")
	f.apply("manager", AddCompatTokenAction, u.Revision, access.CompatTokenChange{User: "manager", Credential: over}, state.CompatTokensFull)
	// Deleting one is a compat credential delete.
	f.apply("manager", DeleteCompatCredentialAction, u.Revision, access.CompatCredentialDelete{User: "manager", Credential: "ci"}, state.Applied)
	c, _ = f.p.Catalog(f.s)
	u, _ = c.User("manager")
	if _, ok = u.CompatTokenByDigest(digest); ok {
		t.Fatal("deleted token still found")
	}
}
