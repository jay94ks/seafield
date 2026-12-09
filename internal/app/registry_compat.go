// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/credentials"
	"github.com/jay94ks/seafield/internal/registry"
	"github.com/jay94ks/seafield/internal/schema"
)

// docker login with a compat password (external-compat contract (2),
// "검증 흐름"): the registry node asks a voter to check the password
// (credential-check), keeps a success for compatOKSeconds and a refusal for
// compatRefusedSeconds, keyed by the credential and its Revision so a change
// to it misses at once, then issues an access token whose subject is that
// account and credential. Every request with the token checks both again.

const (
	compatCheckMethod    = "compat-credential-check"
	compatOKSeconds      = 300
	compatRefusedSeconds = 30
	compatCacheMax       = 4096
)

func init() {
	defineNodeRead((*Runtime).nodeReadCompatCheck, true, compatCheckMethod)
}

// compatCheckRequest is one password a registry node asks the leader (a
// voter) to check. It travels only on the member transport.
type compatCheckRequest struct {
	User, Credential string
	Revision         uint64
	Purpose          string
	Password         []byte
	Source           string
}

func (compatCheckRequest) Format(s fmt.State, _ rune) { _, _ = s.Write([]byte("[compat check]")) }

type compatCheckReply struct{ Code string }

// compatCodes are the answers of a check: "ok", a refusal before the
// password matched ("denied", "throttled"), or one after it.
func compatCode(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, credentials.ErrThrottled):
		return "throttled"
	case errors.Is(err, access.ErrUserDisabled):
		return "user-disabled"
	case errors.Is(err, access.ErrCredentialSuspended):
		return "credential-suspended"
	case errors.Is(err, access.ErrCredentialExpired):
		return "credential-expired"
	}
	return "denied"
}

// compatVerify checks req against the catalog c on this node, which must
// hold the builtin store (a voter).
func (r *Runtime) compatVerify(ctx context.Context, c access.Catalog, req compatCheckRequest) string {
	u, ok := c.User(req.User)
	if !ok || r.credentials == nil {
		return "denied"
	}
	i := slices.IndexFunc(u.Credentials, func(v access.Credential) bool {
		return v.ID == req.Credential && v.Method == access.CompatPassword && v.Revision == req.Revision
	})
	if i < 0 || !slices.Contains(u.Credentials[i].Purposes, req.Purpose) && !slices.Contains(u.Credentials[i].Purposes, access.CompatAllPurposes) {
		return "denied"
	}
	return compatCode(r.credentials.VerifyCompat(ctx, r.controlPolicy.Cluster, u, u.Credentials[i], req.Password, req.Source, time.Now()))
}

// nodeReadCompatCheck serves credential-check on the leader for a member.
func (r *Runtime) nodeReadCompatCheck(ctx context.Context, _ string, caller string, input []byte, v cluster.View) (json.RawMessage, error) {
	req, err := schema.Decode[compatCheckRequest](input)
	defer clear(req.Password)
	if err != nil || len(req.Password) == 0 || len(req.Password) > 1024 || len(req.Source) > 256 || len(caller) < 16 {
		return nil, errors.New("invalid compat credential check")
	}
	c, err := r.controlPolicy.Catalog(v.State)
	if err != nil {
		return nil, err
	}
	// The throttle counts per asking member and its client address.
	req.Source = "member:" + caller[:16] + "/" + req.Source
	return json.Marshal(compatCheckReply{Code: r.compatVerify(ctx, c, req)})
}

// compatCache remembers recent checks by a keyed digest of the password.
type compatCache struct {
	mu      sync.Mutex
	key     []byte
	entries map[[32]byte]compatCacheEntry
}

type compatCacheEntry struct {
	code    string
	expires time.Time
}

var compatChecks compatCache

func (k *compatCache) digest(req compatCheckRequest) [32]byte {
	k.mu.Lock()
	if k.key == nil {
		k.key = make([]byte, 32)
		_, _ = rand.Read(k.key)
		k.entries = map[[32]byte]compatCacheEntry{}
	}
	key := k.key
	k.mu.Unlock()
	m := hmac.New(sha256.New, key)
	fmt.Fprintf(m, "%s\x00%s\x00%d\x00%s\x00", req.User, req.Credential, req.Revision, req.Purpose)
	m.Write(req.Password)
	return [32]byte(m.Sum(nil))
}

func (k *compatCache) get(d [32]byte, now time.Time) (string, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	e, ok := k.entries[d]
	if !ok || !now.Before(e.expires) {
		return "", false
	}
	return e.code, true
}

func (k *compatCache) put(d [32]byte, code string, now time.Time) {
	if code == "throttled" {
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if len(k.entries) >= compatCacheMax {
		for key, e := range k.entries {
			if !now.Before(e.expires) {
				delete(k.entries, key)
			}
		}
		if len(k.entries) >= compatCacheMax {
			clear(k.entries)
		}
	}
	ttl := compatRefusedSeconds * time.Second
	if code == "ok" {
		ttl = compatOKSeconds * time.Second
	}
	k.entries[d] = compatCacheEntry{code: code, expires: now.Add(ttl)}
}

// compatCheck checks a compat password here when this node holds the
// builtin store, else on the leader.
func (r *Runtime) compatCheck(ctx context.Context, c access.Catalog, req compatCheckRequest) string {
	now := time.Now()
	d := compatChecks.digest(req)
	if code, ok := compatChecks.get(d, now); ok {
		return code
	}
	var code string
	u, _ := c.User(req.User)
	i := slices.IndexFunc(u.Credentials, func(v access.Credential) bool { return v.ID == req.Credential })
	if r.credentials != nil && i >= 0 && r.credentials.Ready(u.Credentials[i].VerifierRef) {
		code = r.compatVerify(ctx, c, req)
	} else {
		raw, err := json.Marshal(req)
		if err != nil {
			return "denied"
		}
		reply, err := r.appCall(ctx, compatCheckMethod, raw)
		clear(raw)
		if err != nil || reply.Code != "ok" {
			// Not known: never remembered.
			return "unavailable"
		}
		out, err := schema.Decode[compatCheckReply](reply.Data)
		if err != nil {
			return "unavailable"
		}
		code = out.Code
	}
	compatChecks.put(d, code, now)
	return code
}

// compatRegistryToken is the token endpoint for a compat password, a bearer
// compat token (a secret starting with credentials.CompatTokenPrefix) or an
// access JWT from a pair token's refresh exchange.
func (r *Runtime) compatRegistryToken(ctx context.Context, run control.RegistryRunRef, store *registry.Store, q registry.TokenRequest) (registry.TokenResponse, error) {
	if q.Username == registry.BuildUsername || q.Username == registry.TaskUsername || strings.Contains(q.Username, "/") {
		return registry.TokenResponse{}, registry.ErrUnauthorized
	}
	repo, actions, err := registry.RequestedScope(q.Scope)
	if err != nil {
		return registry.TokenResponse{}, err
	}
	current, p, err := r.registryCurrent(ctx, run)
	if err != nil {
		return registry.TokenResponse{}, err
	}
	catalog, err := p.Catalog(current)
	if err != nil {
		return registry.TokenResponse{}, registry.ErrUnavailable
	}
	u, known := catalog.Username(q.Username)
	if !known {
		return registry.TokenResponse{}, registry.ErrUnauthorized
	}
	var v access.Credential
	now := time.Now().Unix()
	expiresAt := now + int64(run.Spec.TokenSeconds)
	if key, claims, jwtErr := credentials.ParseAccessJWT(q.Secret); jwtErr == nil {
		// An access JWT from a pair token's refresh exchange: a current
		// member signed it, and its credential is checked on every
		// request as any compat subject's is. (A password shaped like a
		// JWT but not signed as one goes on as a password.)
		var until int64
		if v, until, err = compatAccessCredential(p, current, catalog, u, key, claims, "registry", now); err != nil {
			return registry.TokenResponse{}, registry.ErrUnauthorized
		}
		expiresAt = min(expiresAt, until)
	} else if bytes.HasPrefix(q.Secret, []byte(credentials.CompatTokenPrefix)) {
		// A compat token: its digest against this node's own catalog copy,
		// no voter and no throttle (a 32-byte secret is not guessed).
		// Whether it may be used now is CompatRegistryAllowed's.
		digest, shaped := credentials.CompatTokenDigest(q.Secret)
		if !shaped {
			return registry.TokenResponse{}, registry.ErrUnauthorized
		}
		if v, known = u.CompatTokenByDigest(digest); !known {
			return registry.TokenResponse{}, registry.ErrUnauthorized
		}
		if v.TokenFormat != access.CompatTokenBearer {
			// A pair's refresh is exchanged at the token endpoint
			// (POST grant_type=refresh_token), never used here.
			return registry.TokenResponse{}, registry.Refused(registry.ErrUnauthorized, CompatRefreshAtBasicReason)
		}
	} else {
		if v, known = u.CompatPassword("registry"); !known {
			return registry.TokenResponse{}, registry.ErrUnauthorized
		}
		req := compatCheckRequest{User: u.ID, Credential: v.ID, Revision: v.Revision, Purpose: "registry", Password: q.Secret, Source: "registry:" + q.Source}
		switch code := r.compatCheck(ctx, catalog, req); code {
		case "ok":
		case "unavailable", "throttled":
			return registry.TokenResponse{}, registry.ErrUnavailable
		default:
			return registry.TokenResponse{}, registry.ErrUnauthorized
		}
	}
	for _, action := range actions {
		if p.CompatRegistryAllowed(catalog, u.ID, v.ID, v.Revision, run.Spec.Tenant, run.Spec.Node, action, now) != nil {
			return registry.TokenResponse{}, registry.ErrForbidden
		}
	}
	if slices.Contains(actions, "push") && p.RegistryPushAvailable(current, run.Spec) != nil {
		return registry.TokenResponse{}, registry.ErrUnavailable
	}
	actions = slices.Clone(actions)
	slices.Sort(actions)
	grant := registry.Grant{Cluster: p.Cluster, Tenant: run.Spec.Tenant, Registry: run.Spec.ID, Authority: run.Spec.Authority, Repository: repo, Actions: actions,
		Subject: registry.Subject{Compat: &registry.CompatSubject{User: u.ID, Credential: v.ID, Revision: v.Revision}}, IssuedAt: now, ExpiresAt: expiresAt}
	if err = recordRegistryPushLease(ctx, store, grant, true, now); err != nil {
		return registry.TokenResponse{}, err
	}
	response, err := registry.IssueAccess(grant, r.Identity.Private)
	if err != nil {
		return registry.TokenResponse{}, errors.Join(registry.ErrUnauthorized, err)
	}
	response.IssuedAt = time.Unix(grant.IssuedAt, 0).UTC().Format(time.RFC3339)
	return response, nil
}

// compatRegistryRefresh is the registry token endpoint's refresh exchange
// (POST grant_type=refresh_token) for a pair compat token.
func (r *Runtime) compatRegistryRefresh(ctx context.Context, run control.RegistryRunRef, q registry.RefreshRequest) (registry.RefreshResponse, error) {
	if q.Service != run.Spec.Authority {
		return registry.RefreshResponse{}, registry.ErrUnauthorized
	}
	if r.registry.failed.Load() {
		return registry.RefreshResponse{}, registry.ErrUnavailable
	}
	issued, err := r.compatRefreshExchange(ctx, "registry", q.Refresh, q.Next)
	var refused *compatExchangeError
	if errors.As(err, &refused) && !refused.Unavailable {
		return registry.RefreshResponse{}, registry.Refused(registry.ErrUnauthorized, refused.Reason)
	}
	if err != nil {
		return registry.RefreshResponse{}, registry.ErrUnavailable
	}
	return registry.RefreshResponse{AccessToken: issued.Token, ExpiresIn: issued.ExpiresAt - issued.IssuedAt, IssuedAt: time.Unix(issued.IssuedAt, 0).UTC().Format(time.RFC3339)}, nil
}

// compatRegistryExchange is the registry token endpoint's token exchange
// (an outside issuer's JWT for a compat-federation credential).
func (r *Runtime) compatRegistryExchange(ctx context.Context, run control.RegistryRunRef, q registry.ExchangeRequest) (registry.RefreshResponse, error) {
	if q.Service != run.Spec.Authority {
		return registry.RefreshResponse{}, registry.ErrUnauthorized
	}
	if r.registry.failed.Load() {
		return registry.RefreshResponse{}, registry.ErrUnavailable
	}
	issued, err := r.compatFederationExchange(ctx, "registry", q.Username, q.Subject)
	var refused *compatExchangeError
	if errors.As(err, &refused) && !refused.Unavailable {
		return registry.RefreshResponse{}, registry.Refused(registry.ErrUnauthorized, refused.Reason)
	}
	if err != nil {
		return registry.RefreshResponse{}, registry.ErrUnavailable
	}
	return registry.RefreshResponse{AccessToken: issued.Token, ExpiresIn: issued.ExpiresAt - issued.IssuedAt, IssuedAt: time.Unix(issued.IssuedAt, 0).UTC().Format(time.RFC3339)}, nil
}
