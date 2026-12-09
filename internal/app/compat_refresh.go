// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/credentials"
)

// Pair compat tokens at an access point (user account contract (1)
// "refresh 회전", tech lead decisions 2026-12-01). The exchange here is
// shared by every access point that takes compat credentials; the registry
// token endpoint is the first (its OAuth2 POST grant_type=refresh_token).
//
// The node finds the token by the refresh's digest, settles what it can on
// its own committed copy (an unknown, expired or turned-off refresh is
// refused without a write, a retry of a rotation already committed is
// answered at once), and otherwise reports the rotation
// (rotate-compat-refresh) and answers from the committed result.

// Reasons an exchange answers with (access-point codes, not stored).
const (
	CompatRefreshUnknownReason = "COMPAT_REFRESH_UNKNOWN"
	CompatRefreshReusedReason  = "COMPAT_REFRESH_REUSED"
	CompatRefreshExpiredReason = "COMPAT_REFRESH_EXPIRED"
	CompatCredentialOffReason  = "COMPAT_CREDENTIAL_SUSPENDED"
	CompatPurposeReason        = "COMPAT_PURPOSE_NOT_ALLOWED"
	// CompatRefreshAtBasicReason: a pair's refresh given where an access
	// token or bearer token is taken (registry Basic); exchange it first.
	CompatRefreshAtBasicReason = "COMPAT_REFRESH_NOT_ACCESS"
)

// compatExchangeError is a refused exchange (Reason) or one that could not
// be settled now (Unavailable).
type compatExchangeError struct {
	Reason      string
	Unavailable bool
}

func (e *compatExchangeError) Error() string {
	if e.Unavailable {
		return "compat refresh exchange unavailable"
	}
	return "compat refresh exchange refused: " + e.Reason
}

func refreshRefused(reason string) error { return &compatExchangeError{Reason: reason} }

var errRefreshUnavailable = &compatExchangeError{Unavailable: true}

// compatAccess is an issued access JWT.
type compatAccess struct {
	Token               string
	IssuedAt, ExpiresAt int64
}

func refreshReason(err error) string {
	switch {
	case errors.Is(err, access.ErrCompatRefreshExpired):
		return CompatRefreshExpiredReason
	case errors.Is(err, access.ErrCredentialSuspended):
		return CompatCredentialOffReason
	}
	return CompatRefreshUnknownReason
}

// compatRefreshExchange rotates refresh to the refresh whose digest is next
// and issues an access JWT for purpose.
func (r *Runtime) compatRefreshExchange(ctx context.Context, purpose string, refresh []byte, next string) (compatAccess, error) {
	old, shaped := credentials.CompatTokenDigest(refresh)
	if !shaped || !access.ValidTokenDigest(next) || old == next {
		return compatAccess{}, refreshRefused(CompatRefreshUnknownReason)
	}
	for range 3 {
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
		u, v, found := c.CompatPairByRefresh(old)
		if !found {
			return compatAccess{}, refreshRefused(CompatRefreshUnknownReason)
		}
		if !slices.Contains(v.Purposes, purpose) && !slices.Contains(v.Purposes, access.CompatAllPurposes) {
			return compatAccess{}, refreshRefused(CompatPurposeReason)
		}
		now := time.Now().Unix()
		rotation := access.CompatRefresh{User: u.ID, Credential: v.ID, Old: old, Next: next, At: now}
		_, outcome, err := c.WithCompatPairs().RotateCompatRefresh(rotation)
		if err != nil {
			return compatAccess{}, refreshRefused(refreshReason(err))
		}
		if outcome == access.RefreshRetried {
			return r.issueCompatAccess(c, u.ID, v.ID, next, purpose)
		}
		code, index, err := r.compatRefreshReport(ctx, view.State, rotation)
		if err != nil {
			return compatAccess{}, errRefreshUnavailable
		}
		switch code {
		case state.Applied:
		case state.CompatRefreshUnknown:
			return compatAccess{}, refreshRefused(CompatRefreshUnknownReason)
		default:
			// The catalog moved first (ConditionFailed) or the rotation
			// no longer applies (Forbidden): settle it again on newer state.
			continue
		}
		after, err := r.Engine().ReadAtLeast(ctx, index)
		if err != nil {
			return compatAccess{}, errRefreshUnavailable
		}
		committed, err := r.controlPolicy.Catalog(after.State)
		if err != nil {
			return compatAccess{}, errRefreshUnavailable
		}
		// The committed catalog says what happened: rotated to next, or
		// turned off for a reused refresh.
		return r.issueCompatAccess(committed, u.ID, v.ID, next, purpose)
	}
	return compatAccess{}, errRefreshUnavailable
}

// compatRefreshReport signs rotation as this node on s and commits it
// (rotate-compat-refresh). It returns the committed result code and index.
func (r *Runtime) compatRefreshReport(ctx context.Context, s state.State, rotation access.CompatRefresh) (state.Code, uint64, error) {
	self := r.commandIdentity()
	report := control.CompatRefreshReport{Schema: 1, Kind: control.CompatRefreshKind, Cluster: r.controlPolicy.Cluster, Epoch: s.ModuleEpoch(),
		RootRevision: s.Object(control.CatalogKey).Revision, Reporter: self.Public, At: rotation.At,
		User: rotation.User, Credential: rotation.Credential, Old: rotation.Old, Next: rotation.Next}
	report.Signature = ed25519.Sign(self.Private, control.CompatRefreshReportBytes(report))
	raw, err := json.Marshal(report)
	if err != nil {
		return 0, 0, err
	}
	reply, err := r.appCall(ctx, control.CompatRefreshMethod, raw)
	if err != nil {
		return 0, 0, err
	}
	if reply.Committed == nil {
		return 0, 0, errRefreshUnavailable
	}
	return reply.Committed.Result.Code, reply.Committed.Result.Index, nil
}

// issueCompatAccess signs an access JWT for the pair token cred of user on
// c, whose current refresh must be next. It lasts the cluster's access
// token lifetime, and never past the token's own expiry.
func (r *Runtime) issueCompatAccess(c access.Catalog, user, cred, next, purpose string) (compatAccess, error) {
	u, found := c.User(user)
	if !found || !u.Enabled {
		return compatAccess{}, refreshRefused(CompatCredentialOffReason)
	}
	i := slices.IndexFunc(u.Credentials, func(v access.Credential) bool {
		return v.ID == cred && v.Method == access.CompatToken && v.TokenFormat == access.CompatTokenPair
	})
	if i < 0 {
		return compatAccess{}, refreshRefused(CompatRefreshUnknownReason)
	}
	v := u.Credentials[i]
	switch {
	case v.DisabledReason == access.CompatRefreshReused:
		return compatAccess{}, refreshRefused(CompatRefreshReusedReason)
	case !v.Enabled:
		return compatAccess{}, refreshRefused(CompatCredentialOffReason)
	case v.TokenDigest != next:
		return compatAccess{}, refreshRefused(CompatRefreshUnknownReason)
	}
	now := time.Now().Unix()
	expires := now + c.Access().AccessTokenLifetime()
	if v.ExpiresAt != 0 && v.ExpiresAt < expires {
		expires = v.ExpiresAt
	}
	if expires <= now {
		return compatAccess{}, refreshRefused(CompatRefreshExpiredReason)
	}
	return r.signCompatAccess(u.ID, v, purpose, now, expires)
}

// signCompatAccess signs an access JWT for credential v of user, for
// purpose, from now to expires, as this node.
func (r *Runtime) signCompatAccess(user string, v access.Credential, purpose string, now, expires int64) (compatAccess, error) {
	claims := credentials.AccessClaims{Issuer: hex.EncodeToString(r.controlPolicy.Cluster[:]), Subject: user, Audience: purpose,
		Credential: v.ID, Revision: v.Revision, IssuedAt: now, ExpiresAt: expires}
	token, err := credentials.SignAccessJWT(claims, r.commandIdentity().Private)
	if err != nil {
		return compatAccess{}, errRefreshUnavailable
	}
	return compatAccess{Token: token, IssuedAt: now, ExpiresAt: expires}, nil
}

// compatAccessCredential checks an access JWT (its signing key and
// claims, from credentials.ParseAccessJWT) presented for purpose by the
// account u on c and s: signed by a current member key (or one a member
// is still rotating away from, membership.Directory.AccessSignerKey), for this cluster,
// u and purpose, in its lifetime, and its credential at the same revision
// still usable (access.Catalog.CompatCredential). It returns the
// credential and the token's expiry.
func compatAccessCredential(p control.Policy, s state.State, c access.Catalog, u access.User, key [32]byte, claims credentials.AccessClaims, purpose string, now int64) (access.Credential, int64, error) {
	members, err := p.Members(s)
	if err != nil || !members.AccessSignerKey(key) || claims.Issuer != hex.EncodeToString(p.Cluster[:]) || claims.Subject != u.ID || claims.Audience != purpose {
		return access.Credential{}, 0, access.ErrDenied
	}
	if now >= claims.ExpiresAt || claims.IssuedAt > now+c.ClockSkew() {
		return access.Credential{}, 0, access.ErrDenied
	}
	_, v, err := c.CompatCredential(u.ID, claims.Credential, claims.Revision, purpose, now)
	// Access JWTs come from a pair's refresh exchange or a federation
	// exchange only.
	if err != nil || !(v.Method == access.CompatToken && v.TokenFormat == access.CompatTokenPair || v.Method == access.CompatFederation) {
		return access.Credential{}, 0, access.ErrDenied
	}
	return v, claims.ExpiresAt, nil
}
