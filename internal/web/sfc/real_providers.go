// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"context"
	"crypto/rand"
	"encoding/hex"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/userauth"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

func (c *realConn) QueryProviderAccounts(ctx context.Context, feature string) (api.ProviderAccountsReply, error) {
	return realCall(ctx, c, "provider-accounts", func(u userauth.Client, s access.Session) (api.ProviderAccountsReply, error) {
		return u.QueryProviderAccounts(ctx, c.peer, s, control.ProviderAccountsQuery{Feature: feature})
	})
}

func (c *realConn) BorrowProviderKey(ctx context.Context, q userauth.ProviderKeyRequest) (userauth.ProviderKey, error) {
	return realCall(ctx, c, "provider-key", func(u userauth.Client, s access.Session) (userauth.ProviderKey, error) {
		id := make([]byte, 16)
		if _, err := rand.Read(id); err != nil {
			return userauth.ProviderKey{}, err
		}
		return u.BorrowProviderKey(ctx, c.peer, s, "web-key-"+hex.EncodeToString(id), q)
	})
}

func (c *realConn) ProviderKeyCarried(ctx context.Context) (bool, error) {
	return c.clusterHas(ctx, buildinfo.MemberProviderKeyCarrierV1)
}

func (c *realConn) BorrowProviderKeyFor(ctx context.Context, q userauth.ProviderKeyRequest, carrier userauth.ProviderKeySigner) (userauth.ProviderKey, error) {
	return realCall(ctx, c, "provider-key", func(u userauth.Client, s access.Session) (userauth.ProviderKey, error) {
		id := make([]byte, 16)
		if _, err := rand.Read(id); err != nil {
			return userauth.ProviderKey{}, err
		}
		return u.BorrowProviderKeyFor(ctx, c.peer, s, "web-key-"+hex.EncodeToString(id), q, carrier)
	})
}
