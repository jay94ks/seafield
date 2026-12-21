// SPDX-License-Identifier: Apache-2.0

package access

import (
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
)

// External-compat tokens (user account contract (1) "외부 호환 토큰";
// external-compat contract (2)). A
// compat token is one Credential with Method CompatToken. The client that
// asked for it generates the 32-byte secret and shows it once; the change
// and the catalog carry only its SHA-256 (TokenDigest), so the secret never
// reaches sfcd, Raft or a log. Any member node checks a presented token
// against its own catalog copy, with no voter and no vault.
//
//   - TokenFormat "bearer": the secret is used as it is (docker login with
//     the account's username). Other formats come behind their own X10
//     feature.
//   - Purposes, Tenants or Cluster, ReadOnly and ExpiresAt as a compat
//     password; tokens may share purposes, and an account holds at most
//     MaxCompatTokens of them.
//   - The account itself or a system administrator adds one (an automation
//     account's tokens are added by an administrator or by its own wallet
//     key session); revoking is DeleteCompatCredential. Every change moves
//     that credential's Revision only.

// ErrCompatTokensFull: the account holds MaxCompatTokens tokens.
var ErrCompatTokensFull = fmt.Errorf("%w: the account holds %d compat tokens; delete one first", ErrInvalid, MaxCompatTokens)

const (
	CompatTokenBearer = "bearer"
	// CompatTokenPair: the stored secret is a refresh; access tokens
	// (JWT) come from exchanging it, which rotates it (compat_pair.go).
	CompatTokenPair = "pair"
	// MaxCompatTokens caps an account's compat tokens.
	MaxCompatTokens = 20
)

// CompatTokenChange adds one compat token to User. Credential carries the
// whole public record: ID, Method CompatToken, TokenFormat, TokenDigest,
// Label and the compat scope.
type CompatTokenChange struct {
	User       string
	Credential Credential
}

func compatMethod(m Method) bool {
	return m == CompatPassword || m == CompatToken || m == CompatFederation
}

// WithCompatTokens turns compat tokens on for an entry (0.1.0 baseline:
// every catalog entry). It changes no record and is not stored.
func (c Catalog) WithCompatTokens() Catalog {
	c.compatTokens = true
	return c
}

// bringsCompat: a new account (put-user, enroll) carries a compat
// credential, which comes only with its own action. A compat token always
// counts (a build without it does not know the method); a compat password
// only from an entry naming v3, so older entries replay as they did.
func (c Catalog) bringsCompat(u User) bool {
	return slices.ContainsFunc(u.Credentials, func(v Credential) bool {
		return v.Method == CompatToken || v.Method == CompatFederation || v.Method == VPNKey || c.compatTokens && v.Method == CompatPassword
	})
}

// validTokenFields: a known format and lowercase hex SHA-256 digests; a
// refresh expiry and a previous digest only on a pair.
func validTokenFields(v Credential) bool {
	switch v.TokenFormat {
	case CompatTokenBearer:
		if v.PreviousDigest != "" || v.RefreshExpiresAt != 0 {
			return false
		}
	case CompatTokenPair:
		if v.RefreshExpiresAt <= 0 || v.PreviousDigest != "" && (!ValidTokenDigest(v.PreviousDigest) || v.PreviousDigest == v.TokenDigest) {
			return false
		}
	default:
		return false
	}
	return ValidTokenDigest(v.TokenDigest)
}

// ValidTokenDigest: a lowercase hex SHA-256.
func ValidTokenDigest(d string) bool {
	if len(d) != 64 {
		return false
	}
	raw, err := hex.DecodeString(d)
	return err == nil && hex.EncodeToString(raw) == d
}

// AddCompatToken adds a compat token at the entry's signed time at. The
// account itself or a system administrator may; the token's scope follows
// the account (its enabled memberships, the cluster only for a system
// administrator account). The ID and the digest are new to the account.
func (c Catalog) AddCompatToken(actor string, expected uint64, at int64, change CompatTokenChange) (Catalog, error) {
	if !c.credentialRevisions {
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
	if v.TokenFormat == CompatTokenPair {
		// The refresh's lifetime is the cluster's, from this entry's time.
		if !c.compatPairs || v.RefreshExpiresAt != 0 || v.PreviousDigest != "" {
			return c, ErrInvalid
		}
		v.RefreshExpiresAt = at + c.access.RefreshTokenLifetime()
	}
	if v.Method != CompatToken || !v.Enabled || v.Revision != 0 || !identifier(v.ID) || !validTokenFields(v) || !validCompatScope(v) || v.ExpiresAt != 0 && v.ExpiresAt <= at ||
		v.PublicKey != ([32]byte{}) || v.VerifierRef != "" || !validCredentialLabel(v.Label) {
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
	tokens := 0
	for _, o := range u.Credentials {
		// An entry without v4 (replayed as written) keeps the account-only
		// digest check it had; v4 checks every account below.
		if o.ID == v.ID || !c.compatPairs && o.Method == CompatToken && o.TokenDigest == v.TokenDigest {
			return c, ErrConflict
		}
		if o.Method == CompatToken {
			tokens++
		}
	}
	if c.compatPairs && c.compatDigestTaken(v.TokenDigest) {
		return c, ErrConflict
	}
	if tokens >= MaxCompatTokens {
		return c, ErrCompatTokensFull
	}
	next := u
	next.Credentials = append(ownCredentials(u.Credentials), v)
	next.Revision = 0
	return c.replaceUser(expected, next)
}

// CompatTokenByDigest finds the account's compat token whose secret has
// SHA-256 digest (lowercase hex), comparing every token in constant time.
// It says nothing about whether the token may be used now; check that
// with CompatCredential and the account's current scope.
func (u User) CompatTokenByDigest(digest string) (Credential, bool) {
	var found Credential
	ok := 0
	for _, v := range u.Credentials {
		if v.Method != CompatToken || len(v.TokenDigest) != len(digest) {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(v.TokenDigest), []byte(digest)) == 1 {
			found, ok = v, 1
		}
	}
	if ok == 0 {
		return Credential{}, false
	}
	return ownCredentials([]Credential{found})[0], true
}

// CompatTokens is the account's compat tokens, in ID order.
func (u User) CompatTokens() []Credential {
	var out []Credential
	for _, v := range ownCredentials(u.Credentials) {
		if v.Method == CompatToken {
			out = append(out, v)
		}
	}
	slices.SortFunc(out, func(a, b Credential) int { return strings.Compare(a.ID, b.ID) })
	return out
}
