// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

// SetApprovals seeds sfcd's approval items of one scope ("" is the
// cluster level, read by system administrators only). The fake does not
// compute them from its books: a test seeds what sfcd would answer, and a
// change whose action and payload are an item's Approve or Deny decides
// it (Expected must be the item's Revision).
func (f *Fake) SetApprovals(tenant string, items []control.Approval) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.w.approvalItems == nil {
		f.w.approvalItems = map[string][]control.Approval{}
	}
	f.w.approvalItems[tenant] = slices.Clone(items)
}

func (c *fakeConn) Approvals(ctx context.Context, q api.ApprovalsQuery) (api.ApprovalsPage, error) {
	const m = "approvals"
	user, err := c.lockSession(ctx, m)
	if err != nil {
		return api.ApprovalsPage{}, err
	}
	defer c.unlock()
	if !q.Valid() {
		return api.ApprovalsPage{}, fail(m, CodeInvalid, "query")
	}
	w := c.f.w
	if q.Tenant == "" && !w.admin(user) {
		return api.ApprovalsPage{}, nil
	}
	if _, ok := w.role(user, q.Tenant); q.Tenant != "" && !ok && !w.admin(user) {
		return api.ApprovalsPage{}, fail(m, CodeDenied, "")
	}
	states := q.States
	if len(states) == 0 {
		states = []string{control.ApprovalPending}
	}
	items := slices.Clone(w.approvalItems[q.Tenant])
	slices.SortFunc(items, func(a, b control.Approval) int { return strings.Compare(a.Key(), b.Key()) })
	out := api.ApprovalsPage{}
	for _, a := range items {
		out.Revision = max(out.Revision, a.Revision)
		if a.Key() <= q.After || len(q.Kinds) > 0 && !slices.Contains(q.Kinds, a.Kind) || !slices.Contains(states, a.State) || q.Mine && !a.CanDecide {
			continue
		}
		if len(out.Items) == api.ApprovalsPageSize {
			out.Next = out.Items[len(out.Items)-1].Key()
			break
		}
		out.Items = append(out.Items, a)
	}
	return out, nil
}

// applySeededApproval decides a seeded item whose Approve or Deny is this
// change; false when no item names it.
func (c *fakeConn) applySeededApproval(op UserOperation, actor string) (bool, error) {
	w := c.f.w
	ch := op.Change
	same := func(cmd *control.ApprovalCommand) bool {
		if cmd == nil || cmd.Action != ch.Action {
			return false
		}
		var a, b bytes.Buffer
		return json.Compact(&a, cmd.Payload) == nil && json.Compact(&b, ch.Payload) == nil && bytes.Equal(a.Bytes(), b.Bytes())
	}
	found := false
	for tenant, items := range w.approvalItems {
		for i := range items {
			a := &items[i]
			if a.State != control.ApprovalPending || !same(a.Approve) && !same(a.Deny) {
				continue
			}
			if ch.Expected != a.Revision {
				return true, errCAS
			}
			found = true
			a.State = control.ApprovalDenied
			if same(a.Approve) {
				a.State = control.ApprovalApproved
			}
			a.Decision, a.Approve, a.Deny, a.CanDecide = &control.ApprovalDecision{By: actor}, nil, nil, false
			a.Revision++
		}
		w.approvalItems[tenant] = items
	}
	return found, nil
}
