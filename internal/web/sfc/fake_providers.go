// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"errors"
	"slices"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/userauth"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"github.com/jay94ks/seafield/internal/vps"
)

// External provider accounts in sfcd's shape (devel/design/provider-
// accounts.md). The fake keeps the public rows; an account with a VPS
// feature also has its row on the VPS page (fake_vps.go), as sfcd joins
// them. Seeded from Fixture.VPS.Accounts.
type fakeProviders struct {
	rev      uint64
	accounts []control.ProviderPublicAccount
	// sealed holds what the fake "sealed" by box (a voter's memory in
	// sfcd), keys the key of each account; lent counts the keys lent.
	sealed map[[32]byte]fakeProviderKey
	keys   map[string]fakeProviderKey
	lent   int
	// lentFor counts carried loans by the person they went to.
	lentFor map[string]int
}

type fakeProviderKey struct{ access, secret, account []byte }

// keep remembers a sealed key; an ACME CA's account key is made here, as
// the sealing voter does.
func (p *fakeProviders) keep(box [32]byte, in userauth.ProviderCredentialInput) error {
	k := fakeProviderKey{access: slices.Clone(in.AccessKey), secret: slices.Clone(in.SecretKey)}
	if control.ProviderACMEVendor(in.Vendor) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return err
		}
		if k.account, err = x509.MarshalPKCS8PrivateKey(key); err != nil {
			return err
		}
	}
	if p.sealed == nil {
		p.sealed = map[[32]byte]fakeProviderKey{}
	}
	p.sealed[box] = k
	return nil
}

// ProviderKeysLent counts the keys BorrowProviderKey lent (tests).
func (f *Fake) ProviderKeysLent() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.w.providers.lent
}

// BorrowProviderKey models sfcd's lendProviderKey: a system administrator
// whose session credential lists borrow-provider-key by name (no approval
// key), an account with the feature on.
func (c *fakeConn) BorrowProviderKey(ctx context.Context, q userauth.ProviderKeyRequest) (userauth.ProviderKey, error) {
	const m = "provider-key"
	if !q.Valid() {
		return userauth.ProviderKey{}, fail(m, CodeInvalid, "request")
	}
	if err := c.adminOnly(ctx, m); err != nil {
		return userauth.ProviderKey{}, err
	}
	defer c.unlock()
	w := c.f.w
	u := w.users[c.session.User]
	explicit := c.session.Approval == nil && slices.ContainsFunc(u.rec.Credentials, func(cr Credential) bool {
		return cr.ID == c.session.Credential && cr.Enabled && cr.Operations != nil && slices.Contains(cr.Operations, control.BorrowProviderKeyOperation)
	}) && (u.rec.Operations == nil || slices.Contains(u.rec.Operations, control.BorrowProviderKeyOperation))
	if !explicit {
		return userauth.ProviderKey{}, fail(m, CodeDenied, "")
	}
	i := slices.IndexFunc(w.providers.accounts, func(a control.ProviderPublicAccount) bool { return a.Name == q.Account })
	k, ok := w.providers.keys[q.Account]
	if i < 0 || !ok || !slices.Contains(w.providers.accounts[i].Features, q.Feature) {
		return userauth.ProviderKey{}, fail(m, CodeDenied, "")
	}
	return c.lendLocked(q, i, k), nil
}

func (c *fakeConn) lendLocked(q userauth.ProviderKeyRequest, i int, k fakeProviderKey) userauth.ProviderKey {
	w := c.f.w
	w.providers.lent++
	public := w.providers.accounts[i]
	public.Features = slices.Clone(public.Features)
	out := userauth.ProviderKey{Account: q.Account, Feature: q.Feature, Revision: w.providers.rev, ExpiresAt: c.f.now().Add(userauth.ProviderKeyLifetime).Unix(),
		AccessKey: slices.Clone(k.access), SecretKey: slices.Clone(k.secret), Public: &public}
	if q.Feature == control.ProviderACME {
		out.AccountKey = slices.Clone(k.account)
	}
	return out
}

// ProviderKeysLentFor counts the keys BorrowProviderKeyFor lent, by the
// person they were lent to (tests).
func (f *Fake) ProviderKeysLentFor(user string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.w.providers.lentFor[user]
}

func (c *fakeConn) ProviderKeyCarried(ctx context.Context) (bool, error) {
	v, err := c.ServerVersion(ctx)
	if err != nil {
		return false, err
	}
	return hasFeature(v.ClusterFeatures, buildinfo.MemberProviderKeyCarrierV1), nil
}

// BorrowProviderKeyFor models sfcd's carried loan (§4.1): the carrier key
// is an enabled private-key credential listing borrow-provider-key by name
// and its signature verifies; the session's person, whose account does not
// leave that action out, is a system
// administrator, or with q.Tenant a member (dns-read) or manager
// (dns-change) of it.
func (c *fakeConn) BorrowProviderKeyFor(ctx context.Context, q userauth.ProviderKeyRequest, carrier userauth.ProviderKeySigner) (userauth.ProviderKey, error) {
	const m = "provider-key"
	user, err := c.lockSession(ctx, m)
	if err != nil {
		return userauth.ProviderKey{}, err
	}
	defer c.unlock()
	at := c.f.now().Unix()
	q.Carrier = &userauth.ProviderKeyCarrier{PublicKey: carrier.PublicKey(), At: at}
	q.Carrier.Signature = carrier.Sign(userauth.ProviderKeyCarrierMessage([32]byte{}, *c.session, q, at))
	if !q.Valid() {
		return userauth.ProviderKey{}, fail(m, CodeInvalid, "request")
	}
	w := c.f.w
	carried := false
	for _, u := range w.users {
		if !u.rec.Enabled || u.rec.Operations != nil && !slices.Contains(u.rec.Operations, control.BorrowProviderKeyOperation) {
			continue
		}
		for _, cr := range u.rec.Credentials {
			if cr.Enabled && cr.Method == MethodPrivateKey && cr.PublicKey == q.Carrier.PublicKey && cr.Operations != nil && slices.Contains(cr.Operations, control.BorrowProviderKeyOperation) {
				carried = true
			}
		}
	}
	if !carried || !ed25519.Verify(q.Carrier.PublicKey[:], userauth.ProviderKeyCarrierMessage([32]byte{}, *c.session, q, at), q.Carrier.Signature) {
		return userauth.ProviderKey{}, fail(m, CodeDenied, "")
	}
	if u := w.users[user]; u != nil && u.rec.Operations != nil && !slices.Contains(u.rec.Operations, control.BorrowProviderKeyOperation) {
		return userauth.ProviderKey{}, fail(m, CodeDenied, "")
	}
	if q.Tenant == "" {
		if !w.admin(user) {
			return userauth.ProviderKey{}, fail(m, CodeDenied, "")
		}
	} else if r, ok := w.role(user, q.Tenant); !ok || q.Purpose != "dns-read" && r != RoleManager {
		return userauth.ProviderKey{}, fail(m, CodeDenied, "")
	}
	i := slices.IndexFunc(w.providers.accounts, func(a control.ProviderPublicAccount) bool { return a.Name == q.Account })
	k, ok := w.providers.keys[q.Account]
	if i < 0 || !ok || !slices.Contains(w.providers.accounts[i].Features, q.Feature) {
		return userauth.ProviderKey{}, fail(m, CodeDenied, "")
	}
	if w.providers.lentFor == nil {
		w.providers.lentFor = map[string]int{}
	}
	w.providers.lentFor[user]++
	return c.lendLocked(q, i, k), nil
}

func vpsFeatureOf(vendor string) string {
	if v, ok := vps.Lookup(vendor); ok && v.Ownership == vps.Owned {
		return control.ProviderVPSOwned
	}
	return control.ProviderVPSManaged
}

func (w *world) seedProviders() {
	w.providers = fakeProviders{rev: 1}
	for _, a := range w.vps.page.Accounts {
		w.providers.accounts = append(w.providers.accounts, control.ProviderPublicAccount{Name: a.Name, Vendor: a.Vendor, Features: []string{vpsFeatureOf(a.Vendor)}, KeyHint: a.KeyHint, SSHPublic: a.SSHPublic,
			AddedBy: a.AddedBy, AddedAt: a.AddedAt, UpdatedBy: a.UpdatedBy, UpdatedAt: a.UpdatedAt})
	}
	slices.SortFunc(w.providers.accounts, func(a, b control.ProviderPublicAccount) int { return cmpString(a.Name, b.Name) })
}

func (c *fakeConn) QueryProviderAccounts(ctx context.Context, feature string) (api.ProviderAccountsReply, error) {
	const m = "provider-accounts"
	if !(control.ProviderAccountsQuery{Feature: feature}).Valid() {
		return api.ProviderAccountsReply{}, fail(m, CodeInvalid, "feature")
	}
	if err := c.adminOnly(ctx, m); err != nil {
		return api.ProviderAccountsReply{}, err
	}
	defer c.unlock()
	p := c.f.w.providers
	out := api.ProviderAccountsReply{Page: control.ProviderAccountsPage{Revision: p.rev, Accounts: []control.ProviderPublicAccount{}}, RootRevision: fakeRootRevision(p.rev)}
	for _, a := range p.accounts {
		if feature == "" || slices.Contains(a.Features, feature) {
			a.Features, a.Uses = slices.Clone(a.Features), slices.Clone(a.Uses)
			out.Page.Accounts = append(out.Page.Accounts, a)
		}
	}
	return out, nil
}

// providerInUse models sfcd's providerFeatureInUse.
func (w *world) providerInUse(a control.ProviderPublicAccount, feature string) bool {
	switch feature {
	case control.ProviderVPSManaged:
		return slices.ContainsFunc(w.vps.page.Servers, func(v control.VPSServer) bool { return v.Account == a.Name })
	case control.ProviderVPSOwned:
		return slices.ContainsFunc(w.vps.owned.Servers, func(v control.OwnedVPS) bool { return v.Account == a.Name })
	}
	return slices.ContainsFunc(a.Uses, func(u control.ProviderUse) bool { return u.Feature == feature })
}

var errProviderInUse = errors.New("provider account in use")

// applyProviders models the provider accounts reducer.
func (c *fakeConn) applyProviders(op UserOperation, actor string) error {
	w := c.f.w
	if !w.admin(actor) {
		return errForbidden
	}
	p := &w.providers
	if op.Change.Expected != p.rev {
		return errCAS
	}
	now := c.f.now().Unix()
	find := func(name string) int {
		return slices.IndexFunc(p.accounts, func(a control.ProviderPublicAccount) bool { return a.Name == name })
	}
	switch op.Change.Action {
	case ActionPutProviderAccount:
		var q control.ProviderAccountPut
		if decodePayload(op.Change.Payload, &q) != nil || !vps.ValidAccountName(q.Name) || !control.ValidProviderFeatures(q.Vendor, q.Features) {
			return errors.New("payload")
		}
		// As sfcd: a sealed key goes only into the write it was sealed for.
		if q.Credential != nil && q.Credential.Request != op.RequestID {
			return errors.New("the sealed key names another request")
		}
		i := find(q.Name)
		if i < 0 {
			if q.Credential == nil {
				return errors.New("a new account needs a credential")
			}
			if len(p.accounts) >= control.MaxProviderAccounts {
				return errProviderInUse
			}
			p.accounts = append(p.accounts, control.ProviderPublicAccount{Name: q.Name, Vendor: q.Vendor, AddedBy: actor, AddedAt: now})
			slices.SortFunc(p.accounts, func(a, b control.ProviderPublicAccount) int { return cmpString(a.Name, b.Name) })
			i = find(q.Name)
		}
		a := &p.accounts[i]
		if a.Vendor != q.Vendor {
			return errors.New("the vendor never changes")
		}
		for _, f := range a.Features {
			if !slices.Contains(q.Features, f) && w.providerInUse(*a, f) {
				return errProviderInUse
			}
		}
		a.Features, a.TokenExpires, a.ACME, a.UpdatedBy, a.UpdatedAt = slices.Clone(q.Features), q.TokenExpires, q.ACME, actor, now
		if q.Credential != nil {
			a.KeyHint, a.SSHPublic = q.Credential.Hint, q.Credential.SSHPublic
			if k, ok := p.sealed[q.Credential.KeyID]; ok {
				if p.keys == nil {
					p.keys = map[string]fakeProviderKey{}
				}
				p.keys[q.Name] = k
			}
		}
		w.syncVPSAccount(*a, q.Credential != nil)
	case ActionRemoveProviderAccount:
		var q control.ProviderAccountSelection
		if decodePayload(op.Change.Payload, &q) != nil {
			return errors.New("payload")
		}
		i := find(q.Name)
		if i < 0 {
			return errors.New("no such account")
		}
		for _, f := range p.accounts[i].Features {
			if w.providerInUse(p.accounts[i], f) {
				return errProviderInUse
			}
		}
		p.accounts = slices.Delete(p.accounts, i, i+1)
		delete(p.keys, q.Name)
		w.vps.page.Accounts = slices.DeleteFunc(w.vps.page.Accounts, func(a control.VPSPublicAccount) bool { return a.Name == q.Name })
	case ActionMarkProviderUse, ActionUnmarkProviderUse:
		var q control.ProviderUse
		if decodePayload(op.Change.Payload, &q) != nil || !control.ProviderBorrowable(q.Feature) || q.Owner != "web" || q.Ref == "" {
			return errors.New("payload")
		}
		i := find(q.Account)
		if i < 0 || op.Change.Action == ActionMarkProviderUse && !slices.Contains(p.accounts[i].Features, q.Feature) {
			return errors.New("no such account feature")
		}
		a := &p.accounts[i]
		a.Uses = slices.DeleteFunc(a.Uses, func(u control.ProviderUse) bool { return u == q })
		if op.Change.Action == ActionMarkProviderUse {
			a.Uses = append(a.Uses, q)
		}
	default:
		return errors.New("action")
	}
	p.rev++
	return nil
}

// syncVPSAccount keeps the VPS page's row of a (its VPS settings stay) as
// sfcd's VPSAccounts join shows it.
func (w *world) syncVPSAccount(a control.ProviderPublicAccount, newKey bool) {
	rows := &w.vps.page.Accounts
	i := slices.IndexFunc(*rows, func(x control.VPSPublicAccount) bool { return x.Name == a.Name })
	if !slices.Contains(a.Features, control.ProviderVPSManaged) && !slices.Contains(a.Features, control.ProviderVPSOwned) {
		if i >= 0 {
			*rows = slices.Delete(*rows, i, i+1)
		}
		return
	}
	if i < 0 {
		*rows = append(*rows, control.VPSPublicAccount{Name: a.Name})
		slices.SortFunc(*rows, func(x, y control.VPSPublicAccount) int { return cmpString(x.Name, y.Name) })
		i = slices.IndexFunc(*rows, func(x control.VPSPublicAccount) bool { return x.Name == a.Name })
	}
	r := &(*rows)[i]
	r.Vendor, r.KeyHint, r.SSHPublic, r.AddedBy, r.AddedAt, r.UpdatedBy, r.UpdatedAt = a.Vendor, a.KeyHint, a.SSHPublic, a.AddedBy, a.AddedAt, a.UpdatedBy, a.UpdatedAt
	if newKey {
		r.SSHKeyID = "" // a new key brings a new SSH key
	}
}

// fakeRootRevision stands for the Raft index sfcd reports as a book's
// RootRevision: not the book's own Revision, which a change's Expected
// names (a client that sends the root revision is refused, as with sfcd).
func fakeRootRevision(rev uint64) uint64 {
	if rev == 0 {
		return 0
	}
	return rev + 1000
}
