// SPDX-License-Identifier: Apache-2.0

package access

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jay94ks/seafield/internal/federation"
)

// Compat-federation credentials (user account contract (1) "외부 JWT 교환";
// X10 account-compat-federation-v1; tech lead decisions 2026-12-01). The
// credential is a trust rule: an outside issuer's JWT whose audience,
// claims and signing key match it is exchanged at an access point for an
// access JWT of this account, limited to the credential's scope. It keeps
// no secret: only the issuer's public keys, registered beforehand (Jay
// 2026-11-30: no key is ever fetched; an unknown kid is refused). A key
// rotation by the issuer is met by adding its new key before it is used
// (change-compat-federation-keys) and removing the old one after.

const (
	CompatFederation Method = "compat-federation"
	// MaxCompatFederations caps an account's federation credentials.
	MaxCompatFederations = 16
	// Rule bounds.
	maxFederationClaims  = 8
	maxFederationKeys    = 8
	maxFederationText    = 512
	MinFederationSeconds = 60
)

var ErrCompatFederationFull = fmt.Errorf("%w: the account holds %d compat-federation credentials; delete one first", ErrConflict, MaxCompatFederations)

// FederationRule is what a compat-federation credential accepts.
type FederationRule struct {
	// Issuer is the JWT's iss, exactly; Audience a value its aud holds.
	Issuer, Audience string
	// Claims must all match; one names "sub".
	Claims []FederationClaim
	// Keys are the issuer's public keys, by kid.
	Keys []FederationKey
	// MaxAccessSeconds caps the access JWT it gives (0 = the cluster's
	// access token lifetime).
	MaxAccessSeconds int64 `json:",omitempty"`
}

// FederationClaim matches one string claim: equal to Value, or starting
// with it when Prefix.
type FederationClaim struct {
	Name, Value string
	Prefix      bool `json:",omitempty"`
}

// FederationKey is one registered public key: a JWK with public members
// only, for Alg.
type FederationKey struct {
	Kid, Alg string
	JWK      string
}

func federationText(s string) bool {
	return s != "" && len(s) <= maxFederationText && utf8.ValidString(s) && !strings.ContainsAny(s, "\x00\r\n")
}

func validFederationClaim(c FederationClaim) bool {
	reserved := []string{"iss", "aud", "exp", "nbf", "iat", "jti"}
	return federationText(c.Name) && len(c.Name) <= 64 && !slices.Contains(reserved, c.Name) && federationText(c.Value)
}

func validFederationKey(k FederationKey) bool {
	if k.Kid == "" || len(k.Kid) > federation.MaxKid || !utf8.ValidString(k.Kid) || strings.ContainsAny(k.Kid, "\x00\r\n") {
		return false
	}
	_, err := federation.PublicKey(k.Alg, []byte(k.JWK))
	return err == nil
}

func validFederationKeys(keys []FederationKey) bool {
	if len(keys) == 0 || len(keys) > maxFederationKeys {
		return false
	}
	for i, k := range keys {
		if !validFederationKey(k) || slices.ContainsFunc(keys[:i], func(o FederationKey) bool { return o.Kid == k.Kid }) {
			return false
		}
	}
	return true
}

// validFederationRule checks a stored or new rule.
func validFederationRule(r *FederationRule) bool {
	if r == nil || !federationText(r.Issuer) || !federationText(r.Audience) || len(r.Claims) == 0 || len(r.Claims) > maxFederationClaims ||
		r.MaxAccessSeconds != 0 && (r.MaxAccessSeconds < MinFederationSeconds || r.MaxAccessSeconds > AccessTokenMaxSeconds) {
		return false
	}
	sub := false
	for i, c := range r.Claims {
		if !validFederationClaim(c) || slices.ContainsFunc(r.Claims[:i], func(o FederationClaim) bool { return o.Name == c.Name }) {
			return false
		}
		sub = sub || c.Name == "sub"
	}
	return sub && validFederationKeys(r.Keys)
}

func cloneFederation(r *FederationRule) *FederationRule {
	if r == nil {
		return nil
	}
	n := *r
	n.Claims = slices.Clone(r.Claims)
	n.Keys = slices.Clone(r.Keys)
	return &n
}

func equalFederation(a, b *FederationRule) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Issuer == b.Issuer && a.Audience == b.Audience && a.MaxAccessSeconds == b.MaxAccessSeconds && slices.Equal(a.Claims, b.Claims) && slices.Equal(a.Keys, b.Keys)
}

// WithCompatFederation marks the entry that names
// account-compat-federation-v1. It changes no record and is not stored.
func (c Catalog) WithCompatFederation() Catalog {
	c.compatFederation = true
	return c
}

// CompatFederationChange adds one compat-federation credential.
type CompatFederationChange struct {
	User       string
	Credential Credential
}

// AddCompatFederation adds a compat-federation credential at the entry's
// signed time at: the account itself or a system administrator, the scope
// following the account as for a compat token.
func (c Catalog) AddCompatFederation(actor string, expected uint64, at int64, change CompatFederationChange) (Catalog, error) {
	if !c.credentialRevisions || !c.compatFederation {
		return c, ErrInvalid
	}
	u, found := c.users[change.User]
	if !found || actor != change.User && !c.SystemAllowed(actor) || !u.Enabled {
		return c, ErrDenied
	}
	if u.Revision != expected {
		return c, ErrConflict
	}
	v := change.Credential
	v.Federation = cloneFederation(v.Federation)
	if v.Method != CompatFederation || !v.Enabled || v.Revision != 0 || !identifier(v.ID) || !validFederationRule(v.Federation) || !validCompatScope(v) || v.ExpiresAt != 0 && v.ExpiresAt <= at ||
		v.PublicKey != ([32]byte{}) || v.VerifierRef != "" || v.TokenFormat != "" || v.TokenDigest != "" || !validCredentialLabel(v.Label) {
		return c, ErrInvalid
	}
	if v.Cluster && !u.SystemAdmin {
		return c, ErrDenied
	}
	for _, tenant := range v.Tenants {
		m, member := c.members[memberKey(tenant, u.ID)]
		t, known := c.tenants[tenant]
		if !member || !m.Enabled || !known || !t.Enabled || t.Phase != TenantActive {
			return c, ErrDenied
		}
	}
	rules := 0
	for _, o := range u.Credentials {
		if o.ID == v.ID {
			return c, ErrConflict
		}
		if o.Method == CompatFederation {
			rules++
		}
	}
	if rules >= MaxCompatFederations {
		return c, ErrCompatFederationFull
	}
	next := u
	next.Credentials = append(ownCredentials(u.Credentials), v)
	next.Revision = 0
	return c.replaceUser(expected, next)
}

// CompatFederationKeys adds and removes keys of one compat-federation
// credential, at that credential's Revision.
type CompatFederationKeys struct {
	User, Credential string
	Add              []FederationKey `json:",omitempty"`
	Remove           []string        `json:",omitempty"`
}

// ChangeCompatFederationKeys applies a key delta; expected is the
// credential's Revision. At least one key stays.
func (c Catalog) ChangeCompatFederationKeys(actor string, expected uint64, change CompatFederationKeys) (Catalog, error) {
	if !c.credentialRevisions || !c.compatFederation {
		return c, ErrInvalid
	}
	u, found := c.users[change.User]
	if !found || actor != change.User && !c.SystemAllowed(actor) {
		return c, ErrDenied
	}
	i := slices.IndexFunc(u.Credentials, func(v Credential) bool { return v.ID == change.Credential && v.Method == CompatFederation })
	if i < 0 {
		return c, ErrConflict
	}
	if u.Credentials[i].Revision != expected {
		return c, ErrConflict
	}
	if len(change.Add)+len(change.Remove) == 0 {
		return c, ErrInvalid
	}
	v := u.Credentials[i]
	v.Federation = cloneFederation(v.Federation)
	for _, kid := range change.Remove {
		j := slices.IndexFunc(v.Federation.Keys, func(k FederationKey) bool { return k.Kid == kid })
		if j < 0 {
			return c, ErrConflict
		}
		v.Federation.Keys = slices.Delete(v.Federation.Keys, j, j+1)
	}
	for _, k := range change.Add {
		if slices.ContainsFunc(v.Federation.Keys, func(o FederationKey) bool { return o.Kid == k.Kid }) {
			return c, ErrConflict
		}
		v.Federation.Keys = append(v.Federation.Keys, k)
	}
	if !validFederationKeys(v.Federation.Keys) {
		return c, ErrInvalid
	}
	return c.replaceCredential(u, i, v)
}

// CompatFederationsOf is the account's compat-federation credentials whose
// rule names issuer, in ID order.
func (u User) CompatFederationsOf(issuer string) []Credential {
	var out []Credential
	for _, v := range ownCredentials(u.Credentials) {
		if v.Method == CompatFederation && v.Federation != nil && v.Federation.Issuer == issuer {
			out = append(out, v)
		}
	}
	slices.SortFunc(out, func(a, b Credential) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// MatchClaims reports whether every claim rule matches, reading claims
// with value (a string claim's value, false when absent or not a string).
func (r FederationRule) MatchClaims(value func(name string) (string, bool)) bool {
	for _, c := range r.Claims {
		got, ok := value(c.Name)
		if !ok || !c.Prefix && got != c.Value || c.Prefix && !strings.HasPrefix(got, c.Value) {
			return false
		}
	}
	return true
}

// Key is the registered key with this kid.
func (r FederationRule) Key(kid string) (FederationKey, bool) {
	i := slices.IndexFunc(r.Keys, func(k FederationKey) bool { return k.Kid == kid })
	if i < 0 {
		return FederationKey{}, false
	}
	return r.Keys[i], true
}
