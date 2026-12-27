// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"sync"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/rolebudget"
	"github.com/jay94ks/seafield/internal/tenancy"
)

// roleBudgetState is this node's shared budget (internal/rolebudget) and what
// it was last made from.
type roleBudgetState struct {
	mu     sync.Mutex
	budget *rolebudget.Budget
	conns  int64
	bytes  int64
}

// nodeBudgetTotals are the totals of the node budget: the node's effective
// quota (MaxIngressConnections, IngressBufferBytes) or, for a node with none
// committed, what a new node gets.
func nodeBudgetTotals(l tenancy.NodeLimit, found bool) (conns, bytes int64) {
	conns, bytes = int64(tenancy.NewNodeLimit.MaxIngressConnections), int64(tenancy.NewNodeLimit.IngressBufferBytes)
	if found && l.MaxIngressConnections > 0 {
		conns = int64(l.MaxIngressConnections)
	}
	if found && l.IngressBufferBytes > 0 {
		bytes = int64(l.IngressBufferBytes)
	}
	return
}

// reconcileRoleBudget keeps the one budget the node's roles share: made once,
// handed to the ingress manager, its totals following the node quota and its
// ingress role following whether the node holds an instance. A role that goes
// on only stops new use until the count falls under its new share; nothing
// open is closed. Nothing is written to Raft.
func (r *Runtime) reconcileRoleBudget(_ context.Context, v cluster.View) error {
	if r.ingress == nil {
		return nil
	}
	res, err := r.controlPolicy.Resources(v.State)
	if err != nil {
		logsub.Changed(logsub.Ingress, "budget/quota", "the node budget keeps its totals: the node quotas do not read: %v", err)
		return nil
	}
	logsub.ClearChanged(logsub.Ingress, "budget/quota")
	limit, found := res.Quotas.Limit("", r.rootNode)
	conns, bytes := nodeBudgetTotals(limit, found)
	r.roleBudget.apply(r.ingress, conns, bytes)
	return nil
}

// budgetIngress is the ingress manager as the budget's holder.
type budgetIngress interface {
	SetRoleBudget(*rolebudget.Budget)
	RoleActive() bool
}

// apply makes the budget on first use, hands it to the ingress manager, and
// sets its totals and roles.
func (st *roleBudgetState) apply(ingress budgetIngress, conns, bytes int64) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.budget == nil {
		st.budget, st.conns, st.bytes = rolebudget.New(conns, bytes), conns, bytes
		ingress.SetRoleBudget(st.budget)
		logsub.Infof(logsub.Ingress, "the node budget is shared by the roles: %d connections, %d buffer bytes", conns, bytes)
	} else if st.conns != conns || st.bytes != bytes {
		st.budget.SetTotal(conns, bytes)
		st.conns, st.bytes = conns, bytes
		logsub.Infof(logsub.Ingress, "the node budget totals follow the node quota: %d connections, %d buffer bytes", conns, bytes)
	}
	if ingress.RoleActive() {
		st.budget.Enable(rolebudget.Ingress)
	} else {
		st.budget.Disable(rolebudget.Ingress)
	}
}
