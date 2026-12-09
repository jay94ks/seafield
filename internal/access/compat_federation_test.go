// SPDX-License-Identifier: Apache-2.0

package access

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"testing"
)

func edJWK(seed byte) string {
	s := make([]byte, 32)
	s[0] = seed
	k := ed25519.NewKeyFromSeed(s)
	return `{"kty":"OKP","crv":"Ed25519","x":"` + base64.RawURLEncoding.EncodeToString(k.Public().(ed25519.PublicKey)) + `"}`
}

func federationCred(id string, tenants ...string) Credential {
	return Credential{ID: id, Method: CompatFederation, Enabled: true, Purposes: []string{"registry"}, Tenants: tenants, Federation: &FederationRule{
		Issuer: "https://ci.example", Audience: "sfc",
		Claims: []FederationClaim{{Name: "sub", Value: "repo:shop/", Prefix: true}},
		Keys:   []FederationKey{{Kid: "k1", Alg: "EdDSA", JWK: edJWK(1)}},
	}}
}

func addFederation(c Catalog, actor, user string, at int64, v Credential) (Catalog, error) {
	u, _ := c.User(user)
	return c.AddCompatFederation(actor, u.Revision, at, CompatFederationChange{User: user, Credential: v})
}

func federationOf(t *testing.T, c Catalog, user, id string) Credential {
	t.Helper()
	for _, v := range mustUser(t, c, user).Credentials {
		if v.ID == id {
			return v
		}
	}
	t.Fatal("no credential", id)
	return Credential{}
}

// Compat-federation credentials (account-compat-federation-v1): only an
// entry naming the feature adds or changes one; the rule is checked
// (issuer, audience, a sub claim rule, reserved claim names, unique kids,
// usable public keys, lifetime bounds); the scope follows the account; at
// most MaxCompatFederations, refused with a typed error; a key delta names
// the credential's revision, adds and removes by kid, keeps one key, and
// moves only that credential's revision; it never comes with an account's
// creation; delete is a compat credential delete.
func TestCompatFederationAddKeysLimitAndDelete(t *testing.T) {
	base := compatCatalog(t)
	if _, err := addFederation(base, "alice", "alice", 100, federationCred("ci", "first")); !errors.Is(err, ErrInvalid) {
		t.Fatal("added without the feature", err)
	}
	c := base.WithCompatFederation()
	bad := map[string]func(*FederationRule){
		"no issuer":      func(r *FederationRule) { r.Issuer = "" },
		"no audience":    func(r *FederationRule) { r.Audience = "" },
		"no sub rule":    func(r *FederationRule) { r.Claims = []FederationClaim{{Name: "repository", Value: "shop/app"}} },
		"reserved claim": func(r *FederationRule) { r.Claims = append(r.Claims, FederationClaim{Name: "aud", Value: "x"}) },
		"same claim":     func(r *FederationRule) { r.Claims = append(r.Claims, r.Claims[0]) },
		"no key":         func(r *FederationRule) { r.Keys = nil },
		"same kid": func(r *FederationRule) {
			r.Keys = append(r.Keys, FederationKey{Kid: "k1", Alg: "EdDSA", JWK: edJWK(2)})
		},
		"key for alg":    func(r *FederationRule) { r.Keys[0].Alg = "RS256" },
		"bad jwk":        func(r *FederationRule) { r.Keys[0].JWK = `{"kty":"OKP"}` },
		"short lifetime": func(r *FederationRule) { r.MaxAccessSeconds = 10 },
		"long lifetime":  func(r *FederationRule) { r.MaxAccessSeconds = AccessTokenMaxSeconds + 1 },
	}
	for name, change := range bad {
		v := federationCred("ci", "first")
		change(v.Federation)
		if _, err := addFederation(c, "alice", "alice", 100, v); !errors.Is(err, ErrInvalid) {
			t.Fatal("accepted:", name, err)
		}
	}
	if _, err := addFederation(c, "alice", "viewer", 100, federationCred("x", "first")); !errors.Is(err, ErrDenied) {
		t.Fatal("another account's", err)
	}
	if _, err := addFederation(c, "alice", "alice", 100, federationCred("x", "third")); !errors.Is(err, ErrDenied) {
		t.Fatal("tenant outside the account", err)
	}
	c = noErr(addFederation(c, "alice", "alice", 100, federationCred("ci", "first")))
	v := federationOf(t, c, "alice", "ci")
	if v.Revision != c.Revision() || len(mustUser(t, c, "alice").CompatFederationsOf("https://ci.example")) != 1 {
		t.Fatal("added", v.Revision)
	}
	// The stored rule is the caller's copy, not shared.
	public := PublicUserOf(mustUser(t, c, "alice"))
	for _, p := range public.Credentials {
		if p.ID == "ci" && (p.Federation == nil || p.Federation.Keys[0].Kid != "k1") {
			t.Fatal("public rule")
		}
	}
	// Key delta.
	keys := func(expected uint64, add []FederationKey, remove ...string) (Catalog, error) {
		return c.ChangeCompatFederationKeys("alice", expected, CompatFederationKeys{User: "alice", Credential: "ci", Add: add, Remove: remove})
	}
	if _, err := keys(v.Revision+1, []FederationKey{{Kid: "k2", Alg: "EdDSA", JWK: edJWK(2)}}); !errors.Is(err, ErrConflict) {
		t.Fatal("stale credential revision", err)
	}
	if _, err := keys(v.Revision, nil, "k1"); !errors.Is(err, ErrInvalid) {
		t.Fatal("removed the last key", err)
	}
	if _, err := keys(v.Revision, nil, "k9"); !errors.Is(err, ErrConflict) {
		t.Fatal("removed an unknown key", err)
	}
	if _, err := keys(v.Revision, []FederationKey{{Kid: "k1", Alg: "EdDSA", JWK: edJWK(2)}}); !errors.Is(err, ErrConflict) {
		t.Fatal("added a known kid", err)
	}
	rotated := noErr(keys(v.Revision, []FederationKey{{Kid: "k2", Alg: "EdDSA", JWK: edJWK(2)}}, "k1"))
	after := federationOf(t, rotated, "alice", "ci")
	if _, ok := after.Federation.Key("k1"); ok || after.Revision == v.Revision {
		t.Fatal("key delta", after.Federation.Keys)
	}
	if _, ok := after.Federation.Key("k2"); !ok {
		t.Fatal("new key missing")
	}
	if _, err := base.ChangeCompatFederationKeys("alice", v.Revision, CompatFederationKeys{User: "alice", Credential: "ci", Remove: []string{"k1"}}); !errors.Is(err, ErrInvalid) {
		t.Fatal("key change without the feature", err)
	}
	// Up to the limit.
	for i := 1; i < MaxCompatFederations; i++ {
		c = noErr(addFederation(c, "alice", "alice", 100, federationCred(fmt.Sprintf("r%d", i), "first")))
	}
	if _, err := addFederation(c, "alice", "alice", 100, federationCred("over", "first")); !errors.Is(err, ErrCompatFederationFull) {
		t.Fatal("over the limit", err)
	}
	// Delete is a compat credential delete.
	u := mustUser(t, c, "alice")
	if c, err := c.DeleteCompatCredential("alice", u.Revision, CompatCredentialDelete{User: "alice", Credential: "ci"}); err != nil || len(mustUser(t, c, "alice").CompatFederationsOf("https://ci.example")) != MaxCompatFederations-1 {
		t.Fatal("delete", err)
	}
	// Never with an account's creation.
	n := User{ID: "bot", Username: "bot", Enabled: true, AutomationOnly: true, Credentials: []Credential{federationCred("ci")}}
	n.Credentials[0].Tenants = nil
	n.Credentials[0].Cluster = true
	if _, err := c.PutUser("admin", 0, n); err == nil {
		t.Fatal("put-user brought a federation credential")
	}
	// The rule round-trips.
	raw, err := c.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Decode(raw); err != nil {
		t.Fatal("decode", err)
	}
}

func TestFederationRuleMatchesClaims(t *testing.T) {
	r := federationCred("ci").Federation
	r.Claims = append(r.Claims, FederationClaim{Name: "ref", Value: "refs/heads/main"})
	claims := map[string]string{"sub": "repo:shop/app", "ref": "refs/heads/main"}
	get := func(name string) (string, bool) { v, ok := claims[name]; return v, ok }
	if !r.MatchClaims(get) {
		t.Fatal("match")
	}
	claims["ref"] = "refs/heads/main2"
	if r.MatchClaims(get) {
		t.Fatal("exact claim matched a longer value")
	}
	claims["ref"], claims["sub"] = "refs/heads/main", "repo:other/app"
	if r.MatchClaims(get) {
		t.Fatal("prefix matched another value")
	}
	delete(claims, "sub")
	if r.MatchClaims(get) {
		t.Fatal("missing claim matched")
	}
}
