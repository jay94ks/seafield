// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/userauth"
	"github.com/jay94ks/seafield/internal/web/seal"
	"github.com/jay94ks/seafield/internal/web/sfc"
)

// Borrowed provider keys (devel/design/provider-accounts.md §4). DNS and
// ACME keys are sealed in sfcd; the web borrows one from a voter when it
// needs it, with the automation account's borrow key (a credential whose
// action list is only borrowOperations). A key stays in this process's
// memory for at most userauth.ProviderKeyLifetime and is dropped as soon
// as the provider accounts' revision moves past the one it was lent at
// (a new key, a feature turned off, the account removed). It is never
// written to bbolt, a file, a log or an error.

// borrowOperations is the action list of the borrow credential: borrowing,
// and reading the account list whose revision says when a key is stale.
func borrowOperations() []string {
	return []string{control.BorrowProviderKeyOperation, "provider-accounts"}
}

type providerKeyCache struct {
	mu   sync.Mutex
	keys map[string]*userauth.ProviderKey // account "/" feature
	sess *webSession                      // the borrow login, reused while it lasts
}

// drop forgets every key and the borrow login (a new automation key).
func (c *providerKeyCache) drop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.dropLocked()
}

func (c *providerKeyCache) dropLocked() {
	for _, k := range c.keys {
		k.Clear()
	}
	c.keys = nil
	if c.sess != nil {
		c.sess.conn.Close()
		c.sess = nil
	}
}

// sweep drops keys that are expired or older than revision.
func (c *providerKeyCache) sweep(now time.Time, revision uint64) {
	for id, k := range c.keys {
		if k.Revision != revision || !now.Before(time.Unix(k.ExpiresAt, 0)) {
			k.Clear()
			delete(c.keys, id)
		}
	}
}

// Errors of providerKey, mapped by writeProviderKeyError.
var (
	errBorrowMissing     = errors.New("the web automation account or its borrow key is not set up: create and register it in 설정 › 자동 작업 계정 (/system/automation)")
	errProviderMissing   = errors.New("no such provider account with this feature")
	errLoginMayNotBorrow = errors.New("this login's allowed actions don't include borrow-provider-key; use another login or add it")
)

// borrowSigner is the borrow key as a loan carrier (§4.1): it signs a
// person's loan request so sfcd knows the key stays in this process.
type borrowSigner struct{ priv ed25519.PrivateKey }

func (b borrowSigner) PublicKey() (out [32]byte) {
	copy(out[:], b.priv.Public().(ed25519.PublicKey))
	return out
}

func (b borrowSigner) Sign(message []byte) []byte { return ed25519.Sign(b.priv, message) }

// borrowKey opens the sealed borrow key. The caller clears it.
func (s *Server) borrowKey() (borrowSigner, error) {
	a := s.automationRow()
	if a == nil || a.BorrowPublicKey == "" {
		return borrowSigner{}, errBorrowMissing
	}
	seed, err := s.opt.Seal.Get(automationBorrowKey)
	if errors.Is(err, seal.ErrNotFound) {
		return borrowSigner{}, errBorrowMissing
	}
	if err != nil {
		return borrowSigner{}, err
	}
	defer clear(seed)
	if len(seed) != ed25519.SeedSize {
		return borrowSigner{}, errors.New("borrow key: wrong size")
	}
	b := borrowSigner{ed25519.NewKeyFromSeed(seed)}
	if pub := b.PublicKey(); hex.EncodeToString(pub[:]) != a.BorrowPublicKey {
		clear(b.priv)
		return borrowSigner{}, errors.New("borrow key does not match the recorded public key")
	}
	return b, nil
}

// providerKey returns account (feature on) and a copy of its key for
// purpose. The caller clears the copy when done.
//
// who is the person who asked (§4.1): the key is lent to that person's
// own session, which sfcd checks (a system administrator, or with tenant a
// member or manager of it for DNS), and the borrow key only vouches that
// it stays in this process. Such a key is used for that one request and
// never kept. who nil is unattended work (renewal, publishing, checks): the
// automation account's borrow login borrows for itself, and the key is
// kept for reuse.
//
// While a member of the cluster does not take a carried loan (a rolling
// update), a person's request is served the unattended way, behind the web's
// own checks.
func (s *Server) providerKey(ctx context.Context, who *webSession, tenant, account, feature, purpose string) (control.ProviderPublicAccount, userauth.ProviderKey, error) {
	if who != nil {
		var carried bool
		err := who.do(ctx, func(ctx context.Context, c sfc.Conn) error {
			var err error
			carried, err = c.ProviderKeyCarried(ctx)
			return err
		})
		if err != nil {
			return control.ProviderPublicAccount{}, userauth.ProviderKey{}, err
		}
		if carried {
			return s.providerKeyFor(ctx, who, tenant, account, feature, purpose)
		}
	}
	// An ACME key asked without a purpose is for an order, or for the
	// registration when the account has no URL at the CA yet.
	auto := purpose == "" && feature == control.ProviderACME
	if auto {
		purpose = "acme-order"
	}
	q := userauth.ProviderKeyRequest{Account: account, Feature: feature, Purpose: purpose}
	if !q.Valid() {
		return control.ProviderPublicAccount{}, userauth.ProviderKey{}, errProviderMissing
	}
	c := &s.providerKeys
	c.mu.Lock()
	defer c.mu.Unlock()
	var page control.ProviderAccountsPage
	for try := 0; ; try++ {
		if c.sess == nil || !s.now().Before(c.sess.expiresAt) {
			if c.sess != nil {
				c.sess.conn.Close()
				c.sess = nil
			}
			a := s.automationRow()
			if a == nil || a.BorrowPublicKey == "" {
				return control.ProviderPublicAccount{}, userauth.ProviderKey{}, errBorrowMissing
			}
			sess, err := s.keyLogin(ctx, a.Username, automationBorrowKey, a.BorrowPublicKey, "automation-borrow")
			if err != nil {
				return control.ProviderPublicAccount{}, userauth.ProviderKey{}, err
			}
			c.sess = sess
		}
		reply, err := c.sess.conn.QueryProviderAccounts(ctx, feature)
		if err == nil {
			page = reply.Page
			break
		}
		c.sess.conn.Close()
		c.sess = nil
		if try > 0 || ctx.Err() != nil {
			return control.ProviderPublicAccount{}, userauth.ProviderKey{}, err
		}
	}
	c.sweep(s.now(), page.Revision)
	i := slices.IndexFunc(page.Accounts, func(a control.ProviderPublicAccount) bool { return a.Name == account })
	if i < 0 {
		return control.ProviderPublicAccount{}, userauth.ProviderKey{}, errProviderMissing
	}
	if a := page.Accounts[i]; auto && (a.ACME == nil || a.ACME.AccountURL == "") {
		q.Purpose = "acme-register"
	}
	id := account + "/" + feature
	k := c.keys[id]
	if k == nil {
		got, err := c.sess.conn.BorrowProviderKey(ctx, q)
		if err != nil {
			return control.ProviderPublicAccount{}, userauth.ProviderKey{}, err
		}
		if got.Revision != page.Revision {
			// the list moved between the read and the loan: use it once
			// and keep nothing
			return page.Accounts[i], got, nil
		}
		if c.keys == nil {
			c.keys = map[string]*userauth.ProviderKey{}
		}
		k = &got
		c.keys[id] = k
	}
	out := *k
	out.AccessKey, out.SecretKey, out.AccountKey = slices.Clone(k.AccessKey), slices.Clone(k.SecretKey), slices.Clone(k.AccountKey)
	return page.Accounts[i], out, nil
}

// providerKeyFor is providerKey for a person (who).
func (s *Server) providerKeyFor(ctx context.Context, who *webSession, tenant, account, feature, purpose string) (control.ProviderPublicAccount, userauth.ProviderKey, error) {
	q := userauth.ProviderKeyRequest{Account: account, Feature: feature, Purpose: purpose, Tenant: tenant}
	if who.user.SystemAdmin {
		// An administrator reads the list first: a removed account or a
		// feature turned off is said as such (sfcd's refusal does not say
		// why), and an ACME key asked without a purpose is for an order,
		// or for the registration when the CA does not know the account.
		var page control.ProviderAccountsPage
		err := who.do(ctx, func(ctx context.Context, c sfc.Conn) error {
			reply, err := c.QueryProviderAccounts(ctx, feature)
			page = reply.Page
			return err
		})
		if err != nil {
			return control.ProviderPublicAccount{}, userauth.ProviderKey{}, err
		}
		i := slices.IndexFunc(page.Accounts, func(a control.ProviderPublicAccount) bool { return a.Name == account })
		if i < 0 {
			return control.ProviderPublicAccount{}, userauth.ProviderKey{}, errProviderMissing
		}
		if purpose == "" && feature == control.ProviderACME {
			q.Purpose = "acme-order"
			if a := page.Accounts[i]; a.ACME == nil || a.ACME.AccountURL == "" {
				q.Purpose = "acme-register"
			}
		}
	}
	if !q.ValidCarried() {
		return control.ProviderPublicAccount{}, userauth.ProviderKey{}, errProviderMissing
	}
	b, err := s.borrowKey()
	if err != nil {
		return control.ProviderPublicAccount{}, userauth.ProviderKey{}, err
	}
	defer clear(b.priv)
	var got userauth.ProviderKey
	err = who.do(ctx, func(ctx context.Context, c sfc.Conn) error {
		var err error
		got, err = c.BorrowProviderKeyFor(ctx, q, b)
		return err
	})
	if err != nil {
		var me *sfc.Error
		if errors.As(err, &me) && me.Code == sfc.CodeDenied && loginLacksBorrow(ctx, who) {
			err = errLoginMayNotBorrow
		}
		return control.ProviderPublicAccount{}, userauth.ProviderKey{}, err
	}
	if got.Public == nil || got.Public.Name != account {
		got.Clear()
		return control.ProviderPublicAccount{}, userauth.ProviderKey{}, errors.New("sfcd lent the key without the account")
	}
	return *got.Public, got, nil
}

// loginLacksBorrow reports that the account or the credential of who's login
// lists its allowed actions and borrow-provider-key is not one of them. False
// also when the record cannot be read.
func loginLacksBorrow(ctx context.Context, who *webSession) bool {
	lacks := func(ops []string) bool {
		return ops != nil && !slices.Contains(ops, control.BorrowProviderKeyOperation)
	}
	var out bool
	_ = who.do(ctx, func(ctx context.Context, c sfc.Conn) error {
		sess, ok := c.Session()
		if !ok {
			return nil
		}
		u, err := c.OwnCredentials(ctx)
		if err != nil {
			return err
		}
		out = lacks(u.Operations) || slices.ContainsFunc(u.Credentials, func(cr sfc.PublicCredential) bool {
			return (cr.ID == sess.Credential || sess.Approval != nil && cr.PublicKey == sess.Approval.PublicKey) && lacks(cr.Operations)
		})
		return nil
	})
	return out
}

// providerKeyHTTPError is the answer for a providerKey error.
func providerKeyHTTPError(err error) *httpErr {
	var me *sfc.Error
	switch {
	case errors.Is(err, errLoginMayNotBorrow):
		return &httpErr{http.StatusForbidden, "borrow-not-allowed", errLoginMayNotBorrow.Error()}
	case errors.Is(err, errProviderMissing):
		return &httpErr{http.StatusConflict, "provider-missing", "the provider account is gone or this feature is off; pick another in 설정 › 외부 공급자"}
	case errors.Is(err, errBorrowMissing), errors.Is(err, errAutomationMissing):
		return &httpErr{http.StatusServiceUnavailable, "borrow-key-missing", "the web automation account's borrow key is not set up (설정 › 자동 작업 계정)"}
	case errors.As(err, &me) && me.Code == sfc.CodeDenied:
		return &httpErr{http.StatusServiceUnavailable, "borrow-denied", "sfcd refused to lend the key. The login's allowed actions may not include borrow-provider-key (use another login or add it), or the right is missing: a person's request needs that person to be a system administrator (DNS through a tenant: a member reads, a manager changes) and the web's borrow key registered with borrow-provider-key and provider-accounts. Unattended work also needs the automation account to be a system administrator (설정 › 자동 작업 계정)"}
	}
	return &httpErr{http.StatusServiceUnavailable, "borrow-unavailable", "the provider key could not be borrowed: " + automationErrorCode(err)}
}
