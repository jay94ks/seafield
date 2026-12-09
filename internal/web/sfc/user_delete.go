// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"context"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/userauth"
)

// UserDeletePlan: `user-delete-plan` (system administrator) — what
// deleting the account would do: its revision, why it is refused now
// (Code) and what it made that stays.
type UserDeletePlan = control.UserDeletePlan

func (c *realConn) UserDeletePlan(ctx context.Context, user string) (UserDeletePlan, error) {
	return realCall(ctx, c, "user-delete-plan", func(u userauth.Client, s access.Session) (UserDeletePlan, error) {
		return u.UserDeletePlan(ctx, c.peer, s, user)
	})
}

// The fake counts no leftovers; it gives the refusal codes.
func (c *fakeConn) UserDeletePlan(ctx context.Context, user string) (UserDeletePlan, error) {
	const m = "user-delete-plan"
	if err := c.adminOnly(ctx, m); err != nil {
		return UserDeletePlan{}, err
	}
	defer c.unlock()
	u := c.f.w.users[user]
	if u == nil {
		return UserDeletePlan{}, fail(m, CodeMissing, "")
	}
	p := UserDeletePlan{Schema: 1, User: u.rec.ID, Username: u.rec.Username, Revision: u.rec.Revision, MaxTombstones: access.MaxDeletedUsers}
	switch {
	case c.session != nil && c.session.User == user:
		p.Code = control.CodeDeleteSelf
	case u.rec.Enabled:
		p.Code = control.CodeUserEnabled
	}
	return p, nil
}
