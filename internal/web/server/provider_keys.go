// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/userauth"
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
	errBorrowMissing   = errors.New("the web automation account or its borrow key is not set up: create and register it in 설정 › 자동 작업 계정 (/system/automation)")
	errProviderMissing = errors.New("no such provider account with this feature")
)

// providerKey returns account (feature on) and a copy of its key for
// purpose. The caller clears the copy when done.
func (s *Server) providerKey(ctx context.Context, account, feature, purpose string) (control.ProviderPublicAccount, userauth.ProviderKey, error) {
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

// providerKeyHTTPError is the answer for a providerKey error.
func providerKeyHTTPError(err error) *httpErr {
	var me *sfc.Error
	switch {
	case errors.Is(err, errProviderMissing):
		return &httpErr{http.StatusConflict, "provider-missing", "the provider account is gone or this feature is off; pick another in 설정 › 외부 공급자"}
	case errors.Is(err, errBorrowMissing), errors.Is(err, errAutomationMissing):
		return &httpErr{http.StatusServiceUnavailable, "borrow-key-missing", "the web automation account's borrow key is not set up (설정 › 자동 작업 계정)"}
	case errors.As(err, &me) && me.Code == sfc.CodeDenied:
		return &httpErr{http.StatusServiceUnavailable, "borrow-denied", "sfcd refused to lend the key: register the borrow key with borrow-provider-key and provider-accounts"}
	}
	return &httpErr{http.StatusServiceUnavailable, "borrow-unavailable", "the provider key could not be borrowed: " + automationErrorCode(err)}
}
