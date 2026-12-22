// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"sync"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/rolebudget"
	"github.com/jay94ks/seafield/internal/sfcp"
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

// roleFlowCharger charges a relayed flow to the relay role.
type roleFlowCharger struct{ b *rolebudget.Budget }

func (c roleFlowCharger) Use(bytes int64) error {
	return c.b.Use(rolebudget.Relay, rolebudget.Cost{Conns: 1, Bytes: bytes})
}
func (c roleFlowCharger) Release(bytes int64) {
	c.b.Release(rolebudget.Relay, rolebudget.Cost{Conns: 1, Bytes: bytes})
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
// handed to the ingress manager and the transport, its totals following the
// node quota and its roles following what the node does now (ingress when it
// holds an instance or serves a seat, relay when a permit names this node).
// A role that goes on only stops new use until the count falls under its new
// share; nothing open is closed. Nothing is written to Raft.
func (r *Runtime) reconcileRoleBudget(_ context.Context, v cluster.View) error {
	if r.ingress == nil && r.Mesh == nil {
		return nil
	}
	var roles budgetRoles
	if r.ingress != nil {
		roles.ingress = r.ingress
	}
	if r.Mesh != nil {
		roles.flows = r.Mesh
	}
	var limit tenancy.NodeLimit
	found := false
	if res, err := r.controlPolicy.Resources(v.State); err != nil {
		logsub.Changed(logsub.Ingress, "budget/quota", "the node budget keeps its totals: the node quotas do not read")
		return nil
	} else {
		limit, found = res.Quotas.Limit("", r.rootNode)
		logsub.ClearChanged(logsub.Ingress, "budget/quota")
	}
	conns, bytes := nodeBudgetTotals(limit, found)
	relay := false
	if book, err := r.controlPolicy.TransitPermits(v.State); err == nil {
		self := r.Engine().ObservedNodeID()
		for _, p := range book.Permits {
			if p.Relay == self && self != "" {
				relay = true
				break
			}
		}
	}
	r.roleBudget.apply(roles, conns, bytes, relay)
	return nil
}

// budgetRoles are the holders of the node's roles: the ingress manager and the
// transport's flow table (either may be absent).
type budgetRoles struct {
	ingress interface {
		SetRoleBudget(*rolebudget.Budget)
		RoleActive() bool
	}
	flows interface{ SetFlowCharger(sfcp.FlowCharger) }
}

// apply makes the budget on first use, hands it to the holders, and sets its
// totals and roles.
func (st *roleBudgetState) apply(roles budgetRoles, conns, bytes int64, relay bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.budget == nil {
		st.budget, st.conns, st.bytes = rolebudget.New(conns, bytes), conns, bytes
		if roles.ingress != nil {
			roles.ingress.SetRoleBudget(st.budget)
		}
		if roles.flows != nil {
			roles.flows.SetFlowCharger(roleFlowCharger{st.budget})
		}
		logsub.Infof(logsub.Ingress, "the node budget is shared by the roles: %d connections, %d buffer bytes", conns, bytes)
	} else if st.conns != conns || st.bytes != bytes {
		st.budget.SetTotal(conns, bytes)
		st.conns, st.bytes = conns, bytes
		logsub.Infof(logsub.Ingress, "the node budget totals follow the node quota: %d connections, %d buffer bytes", conns, bytes)
	}
	b := st.budget
	if relay {
		b.Enable(rolebudget.Relay)
	} else {
		b.Disable(rolebudget.Relay)
	}
	if roles.ingress != nil {
		if roles.ingress.RoleActive() {
			b.Enable(rolebudget.Ingress)
		} else {
			b.Disable(rolebudget.Ingress)
		}
	}
}
