// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/federation"
)

// External JWT exchange at an access point (user account contract (1)
// "외부 JWT 교환"; tech lead decisions 2026-12-01). An outside issuer's JWT
// (a CI's OIDC token) is checked against the account's compat-federation
// credentials on this node's committed copy, with keys registered
// beforehand only, and exchanged for an access JWT. There is no Raft write.
//
// The JWT must carry jti and end within federationMaxOuter; its jti is
// kept in this node's memory until it ends so this node never exchanges
// it twice. Nodes do not share that memory: it is a per-node best effort,
// bounded by the outer token's short life and the access JWT's.

const (
	FederationUnknownReason   = "COMPAT_FEDERATION_NO_MATCH"
	FederationAmbiguousReason = "COMPAT_FEDERATION_AMBIGUOUS"
	FederationExpiredReason   = "COMPAT_FEDERATION_TOKEN_EXPIRED"
	FederationReplayReason    = "COMPAT_FEDERATION_REPLAY"
	FederationInvalidReason   = "COMPAT_FEDERATION_INVALID_TOKEN"

	federationMaxOuter = 3600
	federationJTIMax   = 65536
)

// federationJTIs remembers exchanged outer tokens (issuer and jti) until
// they end.
type federationJTIs struct {
	mu   sync.Mutex
	seen map[string]int64
}

var exchangedJTIs federationJTIs

// claim records key until expires; false if it is already there or the
// memory is full of live entries (never evicted early).
func (m *federationJTIs) claim(key string, expires, now int64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.seen == nil {
		m.seen = map[string]int64{}
	}
	if until, ok := m.seen[key]; ok && now < until {
		return false
	}
	if len(m.seen) >= federationJTIMax {
		for k, until := range m.seen {
			if now >= until {
				delete(m.seen, k)
			}
		}
		if len(m.seen) >= federationJTIMax {
			return false
		}
	}
	m.seen[key] = expires
	return true
}

// compatFederationExchange exchanges subject (an outside JWT) presented
// for username's account and purpose.
func (r *Runtime) compatFederationExchange(ctx context.Context, purpose, username string, subject []byte) (compatAccess, error) {
	token, err := federation.Parse(subject)
	if err != nil {
		return compatAccess{}, refreshRefused(FederationInvalidReason)
	}
	view, err := r.currentView(ctx)
	if err != nil || view.Local {
		return compatAccess{}, errRefreshUnavailable
	}
	p, err := r.controlPolicy.Current(view.State)
	if err != nil {
		return compatAccess{}, errRefreshUnavailable
	}
	c, err := p.Catalog(view.State)
	if err != nil {
		return compatAccess{}, errRefreshUnavailable
	}
	now := time.Now().Unix()
	u, v, until, claim, err := federationGrant(c, username, token, purpose, now)
	if err != nil {
		return compatAccess{}, err
	}
	if !exchangedJTIs.claim(claim.key, claim.until, now) {
		return compatAccess{}, refreshRefused(FederationReplayReason)
	}
	return r.signCompatAccess(u.ID, v, purpose, now, until)
}

// jtiClaim is the outer token's entry in the per-node jti memory.
type jtiClaim struct {
	key   string
	until int64
}

// federationGrant checks token (an outside JWT) presented for username's
// account and purpose on c at now: exactly one of the account's
// compat-federation credentials takes it (issuer, a registered key by kid
// and alg, audience, claims, signature), the credential is usable for
// purpose now, and the outer token is in its time. It returns the
// credential, the access JWT's end and the jti to remember.
func federationGrant(c access.Catalog, username string, token federation.Token, purpose string, now int64) (access.User, access.Credential, int64, jtiClaim, error) {
	u, known := c.Username(username)
	if !known {
		return access.User{}, access.Credential{}, 0, jtiClaim{}, refreshRefused(FederationUnknownReason)
	}
	issuer, _ := token.String("iss")
	jti, hasJTI := token.String("jti")
	expires, hasExp := token.Time("exp")
	skew := c.ClockSkew()
	if issuer == "" || !hasJTI || jti == "" || len(jti) > 256 || !hasExp {
		return access.User{}, access.Credential{}, 0, jtiClaim{}, refreshRefused(FederationInvalidReason)
	}
	if now >= expires+skew || expires > now+federationMaxOuter+skew {
		return access.User{}, access.Credential{}, 0, jtiClaim{}, refreshRefused(FederationExpiredReason)
	}
	for _, name := range []string{"nbf", "iat"} {
		if at, ok := token.Time(name); ok && at > now+skew {
			return access.User{}, access.Credential{}, 0, jtiClaim{}, refreshRefused(FederationExpiredReason)
		}
	}
	var matched []access.Credential
	for _, v := range u.CompatFederationsOf(issuer) {
		rule := v.Federation
		key, found := rule.Key(token.Header.Kid)
		if !found || key.Alg != token.Header.Alg || !token.Audience(rule.Audience) || !rule.MatchClaims(token.String) {
			continue
		}
		public, err := federation.PublicKey(key.Alg, []byte(key.JWK))
		if err != nil || token.Verify(public) != nil {
			continue
		}
		matched = append(matched, v)
	}
	switch len(matched) {
	case 0:
		return access.User{}, access.Credential{}, 0, jtiClaim{}, refreshRefused(FederationUnknownReason)
	case 1:
	default:
		return access.User{}, access.Credential{}, 0, jtiClaim{}, refreshRefused(FederationAmbiguousReason)
	}
	v := matched[0]
	if _, _, err := c.CompatCredential(u.ID, v.ID, v.Revision, purpose, now); err != nil {
		return access.User{}, access.Credential{}, 0, jtiClaim{}, refreshRefused(CompatCredentialOffReason)
	}
	until := min(now+c.Access().AccessTokenLifetime(), expires)
	if v.Federation.MaxAccessSeconds != 0 {
		until = min(until, now+v.Federation.MaxAccessSeconds)
	}
	if v.ExpiresAt != 0 {
		until = min(until, v.ExpiresAt)
	}
	if until <= now {
		return access.User{}, access.Credential{}, 0, jtiClaim{}, refreshRefused(FederationExpiredReason)
	}
	return u, v, until, jtiClaim{key: issuer + "\x00" + jti, until: expires + skew}, nil
}
