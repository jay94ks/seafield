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

var _ = define(api.DiagnosticsReadMethod, true, func(_ context.Context, s Service, view cluster.View, session access.Session, _ control.DiagnosticsReadQuery) (control.DiagnosticsReadView, string) {
	v, err := s.Policy.ReadDiagnosticsReads(view.State, session, time.Now().Unix())
	if err != nil {
		return control.DiagnosticsReadView{}, "denied"
	}
	return v, "ok"
})

// DiagnosticsReads reads the diagnostics-read grants through target.
func (c Client) DiagnosticsReads(ctx context.Context, target sfcp.Peer, session access.Session) (control.DiagnosticsReadView, error) {
	r, err := call(ctx, c, target, session, api.DiagnosticsReadMethod, control.DiagnosticsReadQuery{})
	if err == nil && !r.Valid() {
		return control.DiagnosticsReadView{}, sfcp.ErrFrame
	}
	return r, err
}
