// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// session-renew is a session request answered on its own path: a member
// that runs no workloads passes it to the leader like any other, and the
// refusal of a session that is turned off carries its reason, which
// typedQuery's generic session check would not.
var _ = defineIngressOwnPath(api.SessionRenewMethod)

func defineIngressOwnPath[P, R any](m api.Method[P, R]) api.Method[P, R] {
	defineOwnPath(m)
	rule := methodRules[m.Name]
	rule.ingress = true
	methodRules[m.Name] = rule
	return m
}

// renewSession issues the session that replaces the request's own (user
// account contract (1), "길이와 연장"). Only a password or token session
// that still verifies against the current catalog is renewed; the new one
// keeps its user, credential, session key, scopes, AuthAt and token
// expiry, and ends no later than access.RenewLimit.
func (s Service) renewSession(view cluster.View, c access.Catalog, binding userBinding, r Request, envelope Envelope) Reply {
	denied := Reply{Schema: 1, Code: "denied"}
	q, ok := paramsOf(r, api.SessionRenewMethod)
	if !ok || envelope.Session == nil {
		return denied
	}
	if !s.Policy.Issuer(s.Self.Public).Enabled || !s.nodeLoginAllowed(view.State, c, "") {
		return Reply{Schema: 1, Code: "not-session-issuer"}
	}
	old := *envelope.Session
	if old.Key != binding.key || access.VerifyRequest(old, binding.challenge, envelope.Body, envelope.Signature) != nil {
		denied.Refusal = &api.Refusal{Code: api.RefuseRequestSignature, Reason: "the request is not signed by this login's key"}
		return denied
	}
	now := time.Now().Unix()
	issuer := s.Policy.Issuer(old.Issuer)
	u, known := c.User(old.User)
	var credential access.Credential
	for _, v := range u.Credentials {
		if v.ID == old.Credential {
			credential = v
		}
	}
	if err := c.VerifySession(old, s.Policy.Cluster, issuer, now); err != nil {
		// The session is the issuer's own proof of the secret: a turned-off
		// account or credential is refused with its reason.
		switch kind, _ := c.ExplainSession(old, s.Policy.Cluster, issuer, now); {
		case kind == access.SessionAccountChanged && known && !u.Enabled:
			return loginRefusal(access.ErrUserDisabled)
		case kind == access.SessionCredentialDisabled && credential.ID != "" && !credential.Enabled:
			return loginRefusal(access.ErrCredentialSuspended)
		}
		denied.Refusal = sessionRefusal(c, old, s.Policy.Cluster, issuer, now)
		return denied
	}
	if !known || credential.Method != access.Password && credential.Method != access.Token {
		return denied
	}
	limit := access.RenewLimit(old, access.DefaultRefreshSeconds)
	if limit <= now {
		denied.Refusal = &api.Refusal{Code: api.RefuseSessionExpired, Reason: "this login can no longer be renewed; log in again"}
		return denied
	}
	expires := min(now+access.SessionLifetime(q.Lifetime), limit)
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return Reply{Schema: 1, Code: "unavailable"}
	}
	authAt := old.AuthAt
	if authAt == 0 {
		authAt = old.IssuedAt
	}
	next := access.Session{Schema: 1, ID: "s" + hex.EncodeToString(nonce[:]), Cluster: s.Policy.Cluster, User: u.ID, Credential: credential.ID, AccountRevision: c.AuthRevision(u), CredentialRevision: c.SessionCredentialRevision(credential), Key: old.Key, Issuer: s.Self.Public, IssuerEpoch: 1, IssuedAt: now, ExpiresAt: expires, Scopes: old.Scopes, AuthAt: authAt, CredentialExpiresAt: old.CredentialExpiresAt}
	next.Signature = ed25519.Sign(s.Self.Private, access.SessionBytes(next))
	if c.VerifyAuthenticationSession(next, s.Policy.Cluster, s.Policy.Issuer(s.Self.Public), now) != nil {
		return denied
	}
	return sessionlessReply(next)
}

// loginAuthTimes are the AuthAt and CredentialExpiresAt a new password or
// token session carries.
func (s Service) loginAuthTimes(issuedAt, tokenExpires int64) (int64, int64) {
	return issuedAt, tokenExpires
}

// RenewSession asks target for a session in place of session (a password
// or token login), lifetime seconds long (0: the server's longest). The
// server refuses a session that has ended or reached its renewal limit;
// those need a new login.
func (c Client) RenewSession(ctx context.Context, target sfcp.Peer, session access.Session, lifetime int64) (access.Session, error) {
	next, err := call(ctx, c, target, session, api.SessionRenewMethod, api.SessionRenewQuery{Lifetime: lifetime})
	if err != nil {
		return access.Session{}, err
	}
	if next.User != session.User || next.Credential != session.Credential || next.Key != session.Key || next.ID == session.ID || c.Verify(next) != nil {
		return access.Session{}, sfcp.ErrAdmission
	}
	return next, nil
}

// CanRenew reports whether target's cluster renews sessions: every 0.1.0
// cluster does (account-session-renew is the baseline).
func (c Client) CanRenew(context.Context, sfcp.Peer) bool { return true }

// streamRenewal checks the renewed session a client sends on a stream that
// original opened (a renew record or frame): the same cluster, user,
// credential and session key, verifying on this server's current view. It
// returns the new session's expiry, the stream's new deadline.
func (s Service) streamRenewal(original access.Session) func(raw []byte) (access.Session, error) {
	return func(raw []byte) (access.Session, error) {
		var next access.Session
		if strict(raw, &next) != nil || !access.RenewalOf(next, original) || access.IsRecoverySession(next) {
			return access.Session{}, access.ErrDenied
		}
		ctx, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		view, err := s.Engine.Read(ctx, false)
		if err != nil {
			return access.Session{}, err
		}
		p, err := s.Policy.Current(view.State)
		if err != nil {
			return access.Session{}, err
		}
		c, err := p.Catalog(view.State)
		if err != nil {
			return access.Session{}, err
		}
		if err = c.VerifySession(next, p.Cluster, p.Issuer(next.Issuer), time.Now().Unix()); err != nil {
			return access.Session{}, err
		}
		return next, nil
	}
}
