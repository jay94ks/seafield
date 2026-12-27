// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"context"
	"errors"

	"github.com/jay94ks/seafield/internal/userauth/api"
)

// TenantSummary is one row of `tenant-summaries`.
type TenantSummary = api.TenantSummary

// ErrNoTenantSummaries: the server's sfcd does not know `tenant-summaries`.
var ErrNoTenantSummaries = errors.New("this server's sfcd does not count tenants")

func (c *realConn) TenantSummaries(ctx context.Context, after string) (Page[TenantSummary], error) {
	const m = "tenant-summaries"
	s, done, err := c.open(ctx, m, true)
	if err != nil {
		return Page[TenantSummary]{}, err
	}
	defer done()
	u, free, err := c.lane(ctx, m)
	if err != nil {
		return Page[TenantSummary]{}, err
	}
	defer free()
	reply, err := u.TenantSummaries(ctx, c.peer, s, after)
	if err != nil {
		var e *Error
		out := realError(m, err)
		// An sfcd that does not know the method refuses it as invalid.
		if errors.As(out, &e) && e.Code == CodeInvalid {
			return Page[TenantSummary]{}, ErrNoTenantSummaries
		}
		return Page[TenantSummary]{}, out
	}
	return Page[TenantSummary]{Items: reply.Items, Next: reply.Next}, nil
}

func (c *fakeConn) TenantSummaries(ctx context.Context, after string) (Page[TenantSummary], error) {
	const m = "tenant-summaries"
	user, err := c.lockSession(ctx, m)
	if err != nil {
		return Page[TenantSummary]{}, err
	}
	defer c.unlock()
	w := c.f.w
	var out Page[TenantSummary]
	for _, t := range sortedKeys(w.tenants) {
		if _, ok := w.role(user, t); t <= after || !ok && !w.admin(user) {
			continue
		}
		out.Items = append(out.Items, TenantSummary{ID: t, Phase: "active", Enabled: true, Nodes: len(w.allowedNodes(t))})
	}
	return out, nil
}
