// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/federation"
)

func federationFixture(t *testing.T) (access.Catalog, ed25519.PrivateKey) {
	t.Helper()
	admin := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{3}, 32))
	a := [32]byte(admin.Public().(ed25519.PublicKey))
	c, _ := access.New(a)
	c, err := c.Enroll(a, access.User{ID: "admin", Username: "admin", Enabled: true, SystemAdmin: true, Credentials: []access.Credential{{ID: "key", Method: access.PrivateKey, PublicKey: a, Enabled: true}}})
	if err != nil {
		t.Fatal(err)
	}
	c = c.WithCredentialRevisions().WithCompatFederation()
	issuer := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{4}, 32))
	jwk := `{"kty":"OKP","crv":"Ed25519","x":"` + base64.RawURLEncoding.EncodeToString(issuer.Public().(ed25519.PublicKey)) + `"}`
	u, _ := c.User("admin")
	for _, id := range []string{"ci", "ci-other"} {
		sub := "repo:shop/app"
		if id == "ci-other" {
			sub = "repo:shop/other"
		}
		v := access.Credential{ID: id, Method: access.CompatFederation, Enabled: true, Purposes: []string{"registry"}, Cluster: true, Federation: &access.FederationRule{
			Issuer: "https://ci.example", Audience: "sfc", MaxAccessSeconds: 600,
			Claims: []access.FederationClaim{{Name: "sub", Value: sub}}, Keys: []access.FederationKey{{Kid: "k1", Alg: "EdDSA", JWK: jwk}}}}
		if c, err = c.AddCompatFederation("admin", u.Revision, 100, access.CompatFederationChange{User: "admin", Credential: v}); err != nil {
			t.Fatal(err)
		}
		u, _ = c.User("admin")
	}
	return c, issuer
}

func outerJWT(t *testing.T, key ed25519.PrivateKey, kid string, claims map[string]any) federation.Token {
	t.Helper()
	enc := base64.RawURLEncoding.EncodeToString
	h, _ := json.Marshal(map[string]string{"alg": "EdDSA", "kid": kid})
	b, _ := json.Marshal(claims)
	input := enc(h) + "." + enc(b)
	token, err := federation.Parse([]byte(input + "." + enc(ed25519.Sign(key, []byte(input)))))
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func refusedWith(err error) string {
	var refused *compatExchangeError
	if errors.As(err, &refused) {
		return refused.Reason
	}
	return ""
}

// The exchange check: the one rule whose issuer, kid, audience, claims and
// signature match takes it; the access JWT ends at the earliest of the
// rule's cap, the cluster's lifetime and the outer token's end; a token
// without jti or exp, past its end, too long, not yet valid, signed by an
// unregistered key or another key, or for an unknown account is refused
// with its reason; two matching rules are ambiguous; a turned-off
// credential is refused.
func TestFederationGrant(t *testing.T) {
	c, issuer := federationFixture(t)
	now := int64(10_000)
	claims := func(change func(map[string]any)) map[string]any {
		m := map[string]any{"iss": "https://ci.example", "aud": "sfc", "sub": "repo:shop/app", "exp": now + 900, "iat": now, "jti": "run-1"}
		if change != nil {
			change(m)
		}
		return m
	}
	u, v, until, claim, err := federationGrant(c, "admin", outerJWT(t, issuer, "k1", claims(nil)), "registry", now)
	if err != nil || u.ID != "admin" || v.ID != "ci" || until != now+600 || claim.until != now+900+c.ClockSkew() {
		t.Fatal("grant", err, v.ID, until)
	}
	if _, _, until, _, _ = federationGrant(c, "admin", outerJWT(t, issuer, "k1", claims(func(m map[string]any) { m["exp"] = now + 120 })), "registry", now); until != now+120 {
		t.Fatal("outer exp does not cap", until)
	}
	other := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{5}, 32))
	for name, tc := range map[string]struct {
		user  string
		token federation.Token
		want  string
	}{
		"no jti":        {"admin", outerJWT(t, issuer, "k1", claims(func(m map[string]any) { delete(m, "jti") })), FederationInvalidReason},
		"no exp":        {"admin", outerJWT(t, issuer, "k1", claims(func(m map[string]any) { delete(m, "exp") })), FederationInvalidReason},
		"ended":         {"admin", outerJWT(t, issuer, "k1", claims(func(m map[string]any) { m["exp"] = now - c.ClockSkew() })), FederationExpiredReason},
		"too long":      {"admin", outerJWT(t, issuer, "k1", claims(func(m map[string]any) { m["exp"] = now + 7200 })), FederationExpiredReason},
		"not yet":       {"admin", outerJWT(t, issuer, "k1", claims(func(m map[string]any) { m["nbf"] = now + c.ClockSkew() + 1 })), FederationExpiredReason},
		"unknown kid":   {"admin", outerJWT(t, issuer, "k9", claims(nil)), FederationUnknownReason},
		"other key":     {"admin", outerJWT(t, other, "k1", claims(nil)), FederationUnknownReason},
		"other aud":     {"admin", outerJWT(t, issuer, "k1", claims(func(m map[string]any) { m["aud"] = "else" })), FederationUnknownReason},
		"other issuer":  {"admin", outerJWT(t, issuer, "k1", claims(func(m map[string]any) { m["iss"] = "https://evil.example" })), FederationUnknownReason},
		"other subject": {"admin", outerJWT(t, issuer, "k1", claims(func(m map[string]any) { m["sub"] = "repo:shop/x" })), FederationUnknownReason},
		"no account":    {"nobody", outerJWT(t, issuer, "k1", claims(nil)), FederationUnknownReason},
	} {
		if _, _, _, _, err := federationGrant(c, tc.user, tc.token, "registry", now); refusedWith(err) != tc.want {
			t.Fatal(name, err)
		}
	}
	// Two rules taking the same token.
	u, _ = c.User("admin")
	twin := u.CompatFederationsOf("https://ci.example")[0]
	twin.ID, twin.Revision = "ci-twin", 0
	twin.Federation = &access.FederationRule{Issuer: twin.Federation.Issuer, Audience: twin.Federation.Audience, Claims: twin.Federation.Claims, Keys: twin.Federation.Keys}
	both, err := c.AddCompatFederation("admin", u.Revision, 100, access.CompatFederationChange{User: "admin", Credential: twin})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, err = federationGrant(both, "admin", outerJWT(t, issuer, "k1", claims(nil)), "registry", now); refusedWith(err) != FederationAmbiguousReason {
		t.Fatal("ambiguous", err)
	}
	// A credential turned off.
	u, _ = c.User("admin")
	if c, err = c.DisableCredential("admin", u.Revision, access.CredentialDisable{User: "admin", Credential: "ci"}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, err = federationGrant(c, "admin", outerJWT(t, issuer, "k1", claims(nil)), "registry", now); refusedWith(err) != CompatCredentialOffReason {
		t.Fatal("turned-off credential", err)
	}
	// The jti memory: once per node until it ends, then free again.
	var m federationJTIs
	if !m.claim("i\x00j", now+10, now) || m.claim("i\x00j", now+10, now+5) || !m.claim("i\x00j", now+20, now+10) {
		t.Fatal("jti memory")
	}
}
