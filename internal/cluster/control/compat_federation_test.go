// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// federationOn: federation is the 0.1.0 baseline and names no feature.
var federationOn = buildinfo.Features{}

func federationRule(seed byte) *access.FederationRule {
	s := make([]byte, 32)
	s[0] = seed
	x := base64.RawURLEncoding.EncodeToString(ed25519.NewKeyFromSeed(s).Public().(ed25519.PublicKey))
	return &access.FederationRule{Issuer: "https://ci.example", Audience: "sfc", Claims: []access.FederationClaim{{Name: "sub", Value: "repo:shop/app"}},
		Keys: []access.FederationKey{{Kid: fmt.Sprintf("k%d", seed), Alg: "EdDSA", JWK: `{"kty":"OKP","crv":"Ed25519","x":"` + x + `"}`}}}
}

// Federation entries through the reducer: a baseline action, so the entry
// names no feature; the account itself
// adds one and changes its keys at the credential's revision; the limit
// is the typed COMPAT_FEDERATION_FULL.
func TestCompatFederationEntries(t *testing.T) {
	f := newNodeStorageFixture(t)
	compatSession(f)
	for _, action := range []string{AddCompatFederationAction, ChangeCompatFederationKeysAction} {
		if got, err := commandFeatures(UserOperation{Change: Change{Action: action}}); err != nil || !got.Empty() {
			t.Fatal(action, "features", got, err)
		}
	}
	c, _ := f.p.Catalog(f.s)
	u, _ := c.User("manager")
	v := access.Credential{ID: "ci", Method: access.CompatFederation, Enabled: true, Purposes: []string{"registry"}, Tenants: []string{"tenant"}, Federation: federationRule(1)}
	f.features = federationOn
	f.apply("manager", AddCompatFederationAction, u.Revision, access.CompatFederationChange{User: "manager", Credential: v}, state.Applied)
	c, _ = f.p.Catalog(f.s)
	u, _ = c.User("manager")
	stored := u.CompatFederationsOf("https://ci.example")
	if len(stored) != 1 {
		t.Fatal("not stored")
	}
	key := federationRule(2).Keys[0]
	f.apply("manager", ChangeCompatFederationKeysAction, stored[0].Revision+1, access.CompatFederationKeys{User: "manager", Credential: "ci", Add: []access.FederationKey{key}}, state.ConditionFailed)
	f.apply("manager", ChangeCompatFederationKeysAction, stored[0].Revision, access.CompatFederationKeys{User: "manager", Credential: "ci", Add: []access.FederationKey{key}, Remove: []string{"k1"}}, state.Applied)
	for i := 1; i < access.MaxCompatFederations; i++ {
		c, _ = f.p.Catalog(f.s)
		u, _ = c.User("manager")
		more := v
		more.ID, more.Federation = fmt.Sprintf("r%d", i), federationRule(1)
		f.apply("manager", AddCompatFederationAction, u.Revision, access.CompatFederationChange{User: "manager", Credential: more}, state.Applied)
	}
	c, _ = f.p.Catalog(f.s)
	u, _ = c.User("manager")
	over := v
	over.ID, over.Federation = "over", federationRule(1)
	f.apply("manager", AddCompatFederationAction, u.Revision, access.CompatFederationChange{User: "manager", Credential: over}, state.CompatFederationFull)
}
