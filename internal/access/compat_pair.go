// SPDX-License-Identifier: Apache-2.0

package access

import (
	"crypto/subtle"
	"fmt"
	"slices"
)

// Pair compat tokens (user account contract (1) "refresh 회전"; tech lead
// decisions 2026-12-01). The
// stored secret of a pair is a refresh. Exchanging it at an access point's
// token endpoint rotates it: the client makes the next refresh and sends
// only its digest with the old secret, a member node reports the rotation
// (rotate-compat-refresh), and the client gets an access JWT. So the
// server never sees a refresh secret, on the first issue or any rotation.
//
//   - Rotation: the current digest moves to PreviousDigest, the new one
//     becomes current, RefreshExpiresAt starts again (the cluster's
//     RefreshTokenSeconds from the report's time). Only that credential's
//     Revision moves, so earlier access tokens end with it.
//   - Retry: the same old secret with the same new digest again (current
//     is the new digest, previous the old one) changes nothing and
//     succeeds, on any node.
//   - Reuse: an old secret already rotated away, with another new digest,
//     is taken for a stolen refresh: the token is turned off with
//     DisabledReason CompatRefreshReused.
//   - Anything else (a digest that is neither) is unknown: refused, no write.

const (
	// CompatRefreshReused: a refresh was presented again after it was
	// rotated away, with another next refresh.
	CompatRefreshReused = "refresh-reused"
)

var (
	// ErrCompatRefreshUnknown: the presented refresh is neither the
	// current nor the previous one of that token.
	ErrCompatRefreshUnknown = fmt.Errorf("%w: the refresh token is not this credential's", ErrInvalid)
	// ErrCompatRefreshExpired: the current refresh has ended.
	ErrCompatRefreshExpired = fmt.Errorf("%w: the refresh token has expired", ErrDenied)
)

// RefreshOutcome is what a rotation did.
type RefreshOutcome uint8

const (
	RefreshRotated RefreshOutcome = iota + 1
	RefreshRetried
	RefreshReused
)

// CompatRefresh is one rotation, as a member node reports it.
type CompatRefresh struct {
	User, Credential string
	// Old is the digest of the presented refresh, Next the digest of the
	// refresh the client made to replace it.
	Old, Next string
	// At is the reporting node's time (unix seconds).
	At int64
}

func validDisabledReason(v Credential) bool {
	if v.DisabledReason == "" {
		return v.DisabledAt == 0
	}
	return v.Method == CompatToken && v.TokenFormat == CompatTokenPair && !v.Enabled && v.DisabledReason == CompatRefreshReused && v.DisabledAt > 0
}

// WithCompatPairs turns pair tokens on for an entry (0.1.0 baseline: every
// catalog entry). It changes no record and is not stored.
func (c Catalog) WithCompatPairs() Catalog {
	c.compatPairs = true
	return c
}

// RotateCompatRefresh applies one reported rotation.
func (c Catalog) RotateCompatRefresh(r CompatRefresh) (Catalog, RefreshOutcome, error) {
	if !c.compatPairs || !ValidTokenDigest(r.Old) || !ValidTokenDigest(r.Next) || r.Old == r.Next || r.At <= 0 {
		return c, 0, ErrInvalid
	}
	u, found := c.users[r.User]
	if !found {
		return c, 0, ErrCompatRefreshUnknown
	}
	i := slices.IndexFunc(u.Credentials, func(v Credential) bool {
		return v.ID == r.Credential && v.Method == CompatToken && v.TokenFormat == CompatTokenPair
	})
	if i < 0 {
		return c, 0, ErrCompatRefreshUnknown
	}
	v := u.Credentials[i]
	switch {
	case v.PreviousDigest == r.Old && v.TokenDigest == r.Next:
		if !v.Enabled || !u.Enabled {
			return c, 0, ErrCredentialSuspended
		}
		return c, RefreshRetried, nil
	case v.PreviousDigest == r.Old:
		if !v.Enabled {
			return c, 0, ErrCredentialSuspended
		}
		v.Enabled, v.DisabledReason, v.DisabledAt = false, CompatRefreshReused, r.At
		n, err := c.replaceCredential(u, i, v)
		return n, RefreshReused, err
	case v.TokenDigest != r.Old:
		return c, 0, ErrCompatRefreshUnknown
	}
	if !v.Enabled || !u.Enabled {
		return c, 0, ErrCredentialSuspended
	}
	if r.At >= v.RefreshExpiresAt || v.ExpiresAt != 0 && r.At >= v.ExpiresAt {
		return c, 0, ErrCompatRefreshExpired
	}
	if c.compatDigestTaken(r.Next) {
		return c, 0, ErrConflict
	}
	v.PreviousDigest, v.TokenDigest, v.RefreshExpiresAt = r.Old, r.Next, r.At+c.access.RefreshTokenLifetime()
	n, err := c.replaceCredential(u, i, v)
	return n, RefreshRotated, err
}

// compatDigestTaken reports whether any compat token of any account holds
// digest as its current or previous digest. The token endpoint finds a pair
// by its refresh alone (CompatPairByRefresh), so a digest names one token
// cluster-wide: an account cannot pick another's digest as its own refresh
// and so make that account's exchange rotate the wrong token.
func (c Catalog) compatDigestTaken(digest string) bool {
	for _, u := range c.users {
		for _, v := range u.Credentials {
			if v.Method == CompatToken && (v.TokenDigest == digest || v.PreviousDigest == digest) {
				return true
			}
		}
	}
	return false
}

// replaceCredential writes credential i of u as v; only its Revision
// moves (credential revisions).
func (c Catalog) replaceCredential(u User, i int, v Credential) (Catalog, error) {
	next := u
	next.Credentials = ownCredentials(u.Credentials)
	v.Revision = 0
	next.Credentials[i] = v
	next.Revision = 0
	return c.replaceUser(u.Revision, next)
}

// CompatPairByRefresh finds the pair token whose current or previous
// refresh has this digest, on any account (the token endpoint is not told
// the account). A previous match is how a reused refresh is noticed.
func (c Catalog) CompatPairByRefresh(digest string) (User, Credential, bool) {
	if !ValidTokenDigest(digest) {
		return User{}, Credential{}, false
	}
	for id, u := range c.users {
		for _, v := range u.Credentials {
			if v.Method != CompatToken || v.TokenFormat != CompatTokenPair {
				continue
			}
			current := subtle.ConstantTimeCompare([]byte(v.TokenDigest), []byte(digest)) == 1
			previous := v.PreviousDigest != "" && subtle.ConstantTimeCompare([]byte(v.PreviousDigest), []byte(digest)) == 1
			if current || previous {
				owned, _ := c.User(id)
				return owned, ownCredentials([]Credential{v})[0], true
			}
		}
	}
	return User{}, Credential{}, false
}
