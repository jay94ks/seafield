// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// NodeSfcdLogs reads one page of a server's sfcd log ring. It needs that
// server's diagnostics-read grant, as the diagnostics bundle does.
func (c Client) NodeSfcdLogs(ctx context.Context, peer sfcp.Peer, session access.Session, q control.NodeSfcdLogsQuery) (control.NodeSfcdLogsPage, error) {
	if !q.Valid() {
		return control.NodeSfcdLogsPage{}, access.ErrInvalid
	}
	page, err := call(ctx, c, peer, session, api.NodeSfcdLogsMethod, q)
	if err != nil {
		return control.NodeSfcdLogsPage{}, err
	}
	if !page.Valid(q) {
		return control.NodeSfcdLogsPage{}, sfcp.ErrAdmission
	}
	return page, nil
}

var _ = define(api.NodeSfcdLogsMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q control.NodeSfcdLogsQuery) (control.NodeSfcdLogsPage, string) {
	if !q.Valid() {
		return control.NodeSfcdLogsPage{}, "invalid"
	}
	read, err := s.Policy.ReadNodeDiagnostics(view.State, session, time.Now().Unix(), q.Node, control.NodeReadDiagnostics)
	if err != nil {
		diagnosticsRefusal(ctx, s, view, session, q.Node)
		return control.NodeSfcdLogsPage{}, "denied"
	}
	if s.NodeSfcdLogs == nil {
		return control.NodeSfcdLogsPage{}, "unavailable"
	}
	page, err := s.NodeSfcdLogs(ctx, control.NodeSfcdLogsRead{Read: read, Query: q})
	if err != nil || !page.Valid(q) {
		return control.NodeSfcdLogsPage{}, "unavailable"
	}
	return page, "ok"
})
