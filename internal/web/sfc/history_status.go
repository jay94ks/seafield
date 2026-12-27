// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"context"
	"errors"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/userauth"
)

// ErrNoHistoryStatus: this server does not have app-history-status.
var ErrNoHistoryStatus = errors.New("the server does not have app-history-status")

func (c *realConn) AppHistoryStatus(ctx context.Context, tenant, app string) (control.AppHistoryStatus, error) {
	out, err := realCall(ctx, c, "app-history-status", func(u userauth.Client, s access.Session) (control.AppHistoryStatus, error) {
		return u.AppHistoryStatus(ctx, c.peer, s, tenant, app)
	})
	// A server refuses a method it does not know as invalid, and the query
	// here is always well formed.
	var refused *Error
	if errors.As(err, &refused) && refused.Code == CodeInvalid {
		return out, ErrNoHistoryStatus
	}
	return out, err
}

// The fake's answer for a known app is that it waits for a renewed request
// ledger, as a real cluster does until then.
func (c *fakeConn) AppHistoryStatus(ctx context.Context, tenant, app string) (control.AppHistoryStatus, error) {
	const m = "app-history-status"
	if err := c.appRead(ctx, m, tenant); err != nil {
		return control.AppHistoryStatus{}, err
	}
	defer c.unlock()
	a := c.f.w.apps[tenant+"/"+app]
	if a == nil {
		return control.AppHistoryStatus{}, fail(m, CodeMissing, "")
	}
	return control.AppHistoryStatus{Schema: 1, Revision: a.view.Revision, Blocked: control.HistoryEpoch}, nil
}
