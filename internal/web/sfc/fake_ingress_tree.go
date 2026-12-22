// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"context"
	"errors"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// The ingress tree (control/ingress-tree) in the fake: the book is
// control.IngressTreeState and every change runs control.ApplyIngressBook,
// so plans and refusals are sfcd's. A cluster scope change needs a system
// administrator, a tenant scope change a manager of that tenant (the fake's
// ManageRoutes). The root of IngressTreeKey is checked only against the
// future (sfcd #1163); Expected is the scope root or the slot revision.

func (w *world) ingressBook() control.IngressTreeState {
	if w.ingressTree.Roots == nil {
		w.ingressTree = control.IngressTreeState{Roots: map[string]uint64{}, Tree: tree.Tree{Points: map[string]tree.Point{}, Slots: map[string]tree.Slot{}}}
	}
	return w.ingressTree
}

func (w *world) ingressTreeAllowed(user, action string, v control.IngressTreeChange) bool {
	if v.Scope == control.IngressClusterScope {
		return w.admin(user)
	}
	return action != control.IngressACMEAction && w.canManage(user, v.Scope)
}

// SetIngressTree replaces the fake's tree records (a fixture).
func (f *Fake) SetIngressTree(t tree.Tree, roots map[string]uint64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.w.ingressTree = control.IngressTreeState{Revision: f.w.ingressTree.Revision + 1, Roots: roots, Tree: t.Clone()}
	if roots == nil {
		f.w.ingressTree.Roots = map[string]uint64{}
	}
	f.w.bumpKey(control.IngressTreeKey)
}

func (c *fakeConn) IngressTree(ctx context.Context, scope string) (IngressTreeRead, error) {
	const m = "ingress-tree"
	user, err := c.lockSession(ctx, m)
	if err != nil {
		return IngressTreeRead{}, err
	}
	defer c.unlock()
	w := c.f.w
	if scope == control.IngressClusterScope && !w.admin(user) || scope != control.IngressClusterScope && !w.canRead(user, scope) {
		return IngressTreeRead{}, fail(m, CodeDenied, "")
	}
	return IngressTreeRead{View: control.IngressTreeViewOf(w.ingressBook(), scope), RootRevision: w.keyRoot(control.IngressTreeKey)}, nil
}

func (c *fakeConn) PlanIngressTree(ctx context.Context, action string, change control.IngressTreeChange, expected uint64) (IngressTreePlan, error) {
	const m = "ingress-tree-plan"
	user, err := c.lockSession(ctx, m)
	if err != nil {
		return IngressTreePlan{}, err
	}
	defer c.unlock()
	w := c.f.w
	switch action {
	case ActionIngressTreeChange, ActionIngressSlotControl, ActionIngressACME:
	default:
		return IngressTreePlan{}, fail(m, CodeInvalid, "action")
	}
	if !w.ingressTreeAllowed(user, action, change) {
		return IngressTreePlan{}, fail(m, CodeDenied, "")
	}
	r, next, err := control.PlanIngressBook(w.ingressBook(), action, change, expected, user, w.now().Unix(), control.IngressEnv{})
	if err != nil {
		var e *tree.Error
		if !errors.As(err, &e) {
			return IngressTreePlan{}, fail(m, CodeInvalid, err.Error())
		}
		return IngressTreePlan{Code: string(e.Code), At: e.At, Why: e.Why}, nil
	}
	return IngressTreePlan{Revision: next, Changed: r.Changed, Warnings: r.Warnings}, nil
}

func (c *fakeConn) applyIngressTree(op UserOperation, actor string) error {
	w := c.f.w
	var v control.IngressTreeChange
	if decodePayload(op.Change.Payload, &v) != nil {
		return errors.New("payload")
	}
	if !w.ingressTreeAllowed(actor, op.Change.Action, v) {
		return errForbidden
	}
	next, err := control.ApplyIngressBook(w.ingressBook(), op.Change.Action, v, op.Change.Expected, op.Session.User, op.At, control.IngressEnv{})
	if err != nil {
		if tree.CodeOf(err) == tree.CodeInvalid {
			return errors.New("invalid")
		}
		return errCAS
	}
	w.ingressTree = next
	return nil
}
