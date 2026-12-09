// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"slices"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/credentials"
	"github.com/jay94ks/seafield/internal/userauth"
)

// Compat passwords (external-compat contract (2),
// docs/reference/client-authentication.md): a password tools use with the
// account's username. The web sends it to one voter
// (compat-password-stage), gets a signed CompatFact and the caller submits
// set-compat-password with it. The password is in memory for that one call.

const (
	ActionSetCompatPassword      = control.SetCompatPasswordAction
	ActionDeleteCompatCredential = control.DeleteCompatCredentialAction
	ActionSetAccessPolicy        = control.AccessPolicyAction
	// CodeCompatSameAsAccount: the compat password is the account password.
	CodeCompatSameAsAccount Code = userauth.CodeCompatSameAsAccount
)

// CompatStage is what a new compat password opens; the Conn fills the
// cluster, voter, nonce and time.
type CompatStage struct {
	User, Username, Credential string
	Expected                   uint64 // the account revision
	Purposes, Tenants          []string
	Cluster, ReadOnly          bool
	ExpiresAt                  int64 // Unix seconds, 0 never
}

func (q CompatStage) request(cluster, owner [32]byte, now time.Time) (credentials.CompatRequest, error) {
	r := credentials.CompatRequest{Schema: 1, Cluster: cluster, Owner: owner, User: q.User, Username: q.Username, Credential: q.Credential,
		ExpectedUserRevision: q.Expected, At: now.Unix(), Purposes: slices.Clone(q.Purposes), Tenants: slices.Clone(q.Tenants),
		ClusterScope: q.Cluster, ReadOnly: q.ReadOnly, ExpiresAt: q.ExpiresAt}
	if _, err := rand.Read(r.Operation[:]); err != nil {
		return r, err
	}
	return r, nil
}

func (c *realConn) StageCompatPassword(ctx context.Context, q CompatStage, password []byte) (credentials.CompatFact, error) {
	const m = "compat-password-stage"
	if !credentials.ValidCompatPassword(password) {
		return credentials.CompatFact{}, fail(m, CodeInvalid, "password")
	}
	s, done, err := c.open(ctx, m, true)
	if err != nil {
		return credentials.CompatFact{}, err
	}
	defer done()
	owner := c.peer
	r, err := q.request(c.c.Cluster, [32]byte(owner.Key), time.Now())
	if err != nil || !r.Valid() {
		return credentials.CompatFact{}, fail(m, CodeInvalid, "request")
	}
	fact, err := c.c.StageCompatPassword(ctx, owner, s, r, password)
	var code *userauth.Error
	if err != nil && (!errors.As(err, &code) || code.Code == "transport" || code.Code == "credential-write-unknown") {
		// The write may have landed: ask once, never send it again.
		fact, err = c.c.ObserveCompatPassword(ctx, owner, s, r)
	}
	if err != nil {
		return credentials.CompatFact{}, realError(m, err)
	}
	return fact, nil
}

// --- fake ---

// fakeCompat is a compat password the fake sealed, before
// set-compat-password names it.
type fakeCompat struct {
	request  credentials.CompatRequest
	password string
}

func (c *fakeConn) StageCompatPassword(ctx context.Context, q CompatStage, password []byte) (credentials.CompatFact, error) {
	const m = "compat-password-stage"
	actor, err := c.lockSession(ctx, m)
	if err != nil {
		return credentials.CompatFact{}, err
	}
	defer c.unlock()
	w := c.f.w
	u := w.users[actor]
	if !credentials.ValidCompatPassword(password) || q.User != actor {
		return credentials.CompatFact{}, fail(m, CodeInvalid, "password")
	}
	if u.secret != "" && subtle.ConstantTimeCompare([]byte(u.secret), password) == 1 {
		return credentials.CompatFact{}, fail(m, CodeCompatSameAsAccount, "")
	}
	r, err := q.request(w.cluster, pub32(w.issuer), c.f.now())
	if err != nil || !r.Valid() {
		return credentials.CompatFact{}, fail(m, CodeInvalid, "request")
	}
	fact, err := credentials.SignCompatFact(r, w.issuer)
	if err != nil {
		return credentials.CompatFact{}, fail(m, CodeInvalid, "request")
	}
	if w.compat == nil {
		w.compat = map[string]fakeCompat{}
	}
	w.compat[hex.EncodeToString(r.Operation[:])] = fakeCompat{request: r, password: string(password)}
	return fact, nil
}

// CompatPassword is a compat password the fake holds for username and
// purpose (tests check the value reached it).
func (f *Fake) CompatPassword(username, purpose string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, u := range f.w.users {
		if u.rec.Username != username {
			continue
		}
		for _, cr := range u.rec.Credentials {
			if cr.Method == access.CompatPassword && cr.Enabled && (slices.Contains(cr.Purposes, purpose) || slices.Contains(cr.Purposes, access.CompatAllPurposes)) {
				p, ok := u.compat[cr.ID]
				return p, ok
			}
		}
	}
	return "", false
}

// fakeSetCompat applies set-compat-password: the fact must be one the
// fake sealed for the acting account.
func (w *world) fakeSetCompat(actor string, expected, next uint64, f credentials.CompatFact) error {
	if !f.Verify() || !ed25519.PublicKey(f.Request.Owner[:]).Equal(w.issuer.Public()) {
		return errors.New("fact")
	}
	key := hex.EncodeToString(f.Request.Operation[:])
	staged, ok := w.compat[key]
	if !ok || !staged.request.Equal(f.Request) || f.Request.User != actor {
		return errForbidden
	}
	u := w.users[actor]
	if expected != u.rec.Revision || f.Request.ExpectedUserRevision != expected {
		return errCAS
	}
	cr := f.Request.CredentialRecord()
	cr.Revision = next
	rec := cloneUser(u.rec)
	i := slices.IndexFunc(rec.Credentials, func(v Credential) bool { return v.ID == cr.ID })
	switch {
	case i >= 0 && rec.Credentials[i].Method != access.CompatPassword:
		return errors.New("credential is not a compat password")
	case i >= 0:
		rec.Credentials[i] = cr
	default:
		n := 0
		for _, v := range rec.Credentials {
			if v.Method == access.CompatPassword {
				n++
				if slices.Contains(v.Purposes, access.CompatAllPurposes) || slices.Contains(cr.Purposes, access.CompatAllPurposes) || slices.ContainsFunc(v.Purposes, func(p string) bool { return slices.Contains(cr.Purposes, p) }) {
					return errors.New("purposes overlap")
				}
			}
		}
		if n >= access.MaxCompatPasswords {
			return errors.New("too many compat passwords")
		}
		rec.Credentials = append(rec.Credentials, cr)
	}
	rec.Revision = next
	u.rec = rec
	if u.compat == nil {
		u.compat = map[string]string{}
	}
	u.compat[cr.ID] = staged.password
	delete(w.compat, key)
	return nil
}

// fakeDeleteCompat applies delete-compat-credential: the account itself or
// a system administrator; with Tenant only that tenant leaves the scope.
func (w *world) fakeDeleteCompat(actor string, expected, next uint64, v access.CompatCredentialDelete) error {
	u := w.users[v.User]
	if u == nil {
		return errors.New("user")
	}
	if v.User != actor && !w.admin(actor) && (v.Tenant == "" || !w.canManage(actor, v.Tenant)) {
		return errForbidden
	}
	if expected != u.rec.Revision {
		return errCAS
	}
	rec := cloneUser(u.rec)
	i := slices.IndexFunc(rec.Credentials, func(c Credential) bool {
		return c.ID == v.Credential && (c.Method == access.CompatPassword || c.Method == access.CompatToken || c.Method == access.CompatFederation)
	})
	if i < 0 {
		return errors.New("unknown compat credential")
	}
	cr := rec.Credentials[i]
	if v.Tenant != "" {
		j := slices.Index(cr.Tenants, v.Tenant)
		if j < 0 {
			return errors.New("tenant not in scope")
		}
		cr.Tenants = slices.Delete(slices.Clone(cr.Tenants), j, j+1)
		cr.Revision = next
		rec.Credentials[i] = cr
	}
	if v.Tenant == "" || len(cr.Tenants) == 0 {
		rec.Credentials = slices.Delete(rec.Credentials, i, i+1)
		delete(u.compat, v.Credential)
	}
	rec.Revision = next
	u.rec = rec
	return nil
}

// fakeSetAccessPolicy applies set-access-policy (system administrator,
// the policy's own revision as Expected).
func (w *world) fakeSetAccessPolicy(actor string, expected, next uint64, v access.AccessPolicyChange) error {
	if !w.admin(actor) {
		return errForbidden
	}
	if v.AccessTokenSeconds == nil && v.RefreshTokenSeconds == nil {
		return errors.New("payload")
	}
	if expected != w.accessPolicy.Revision {
		return errCAS
	}
	p := w.accessPolicy
	if v.AccessTokenSeconds != nil {
		p.AccessTokenSeconds = *v.AccessTokenSeconds
	}
	if v.RefreshTokenSeconds != nil {
		p.RefreshTokenSeconds = *v.RefreshTokenSeconds
	}
	if !p.Valid() {
		return errors.New("invalid access policy")
	}
	p.Revision = next
	w.accessPolicy = p
	return nil
}
