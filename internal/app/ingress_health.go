// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// ingressHealth lists, or checks at once, the backends this node's
// ingress holds down that the session may see (or check). A request for
// another node is relayed there by userauth.
func (r *Runtime) ingressHealth(_ context.Context, session access.Session, op control.IngressHealth) (control.IngressHealthResult, error) {
	if r.installation == nil || !op.Valid() || op.Node != r.installation.record.Root.Self.ID {
		return control.IngressHealthResult{}, sfcp.ErrAdmission
	}
	out := control.IngressHealthResult{Schema: 1, Node: op.Node, Action: op.Action}
	if r.ingress == nil {
		out.Code = "INGRESS_HEALTH_UNAVAILABLE"
		return out, nil
	}
	view, err := r.Engine().Read(r.ctx, false)
	if err != nil {
		return control.IngressHealthResult{}, err
	}
	see, check, err := r.controlPolicy.IngressHealthAccess(view.State, session, time.Now().Unix())
	if err != nil {
		return control.IngressHealthResult{}, err
	}
	if op.Action == "check" {
		out.Checked = r.ingress.CheckDownNow(check)
	}
	out.Down = []ingress.BackendDown{}
	for _, d := range r.ingress.DownBackends() {
		if see(d.Tenant) {
			out.Down = append(out.Down, d)
		}
	}
	return out, nil
}
