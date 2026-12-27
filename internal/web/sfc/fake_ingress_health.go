// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"context"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/ingress"
)

// SetBackendDown sets the backends node holds down (nil clears them).
func (f *Fake) SetBackendDown(node string, rows []ingress.BackendDown) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.w.backendDown == nil {
		f.w.backendDown = map[string][]ingress.BackendDown{}
	}
	f.w.backendDown[node] = append([]ingress.BackendDown(nil), rows...)
}

// SetHealthTruncated makes ingress-health-list name nodes as shortened.
func (f *Fake) SetHealthTruncated(nodes ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.w.healthCut = nodes
}

// IngressHealth models a node's down backends: list shows the rows the
// session may see (a cluster manager all, a tenant member its tenant's),
// and check probes the rows it may check (a cluster manager, a tenant's
// manager); the fake's probe always finds them healthy again.
func (c *fakeConn) IngressHealth(ctx context.Context, op control.IngressHealth) (control.IngressHealthResult, error) {
	const m = "ingress-health"
	user, err := c.lockSession(ctx, m)
	if err != nil {
		return control.IngressHealthResult{}, err
	}
	defer c.unlock()
	if !op.Valid() {
		return control.IngressHealthResult{}, fail(m, CodeInvalid, "")
	}
	w := c.f.w
	if !w.knownNode(op.Node) {
		return control.IngressHealthResult{}, fail(m, CodeDenied, "")
	}
	out := control.IngressHealthResult{Schema: 1, Node: op.Node, Action: op.Action}
	admin := w.admin(user)
	see := func(t string) bool { return admin || t != "" && w.canRead(user, t) }
	check := func(t string) bool { return admin || t != "" && w.canManage(user, t) }
	var kept []ingress.BackendDown
	for _, d := range w.backendDown[op.Node] {
		switch {
		case op.Action == "check" && check(d.Tenant):
			out.Checked++
		case op.Action == "list" && see(d.Tenant):
			out.Down = append(out.Down, d)
			kept = append(kept, d)
		default:
			kept = append(kept, d)
		}
	}
	if op.Action == "check" {
		w.backendDown[op.Node] = kept
	}
	return out, nil
}
