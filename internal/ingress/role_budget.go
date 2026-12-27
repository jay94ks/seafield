// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/rolebudget"
)

// SetRoleBudget makes this node's connections count against the budget its
// roles share (internal/rolebudget): every open HTTP gateway connection that
// reaches an ingress takes one connection of the ingress role's share (its
// buffers are the ingress instance's reserved BufferBytes, already counted),
// so the roles' shares never pass the node's connection quota the budget was
// made from. nil (the default) charges nothing. A connection already open
// keeps the budget it was admitted under.
func (m *Manager) SetRoleBudget(b *rolebudget.Budget) {
	m.roles.Store(b)
	if b != nil && m.RoleActive() {
		b.Enable(rolebudget.Ingress)
	}
}

// RoleActive says whether this node plays the ingress role now: it holds an
// ingress instance. A node that holds none takes no share of the node budget.
func (m *Manager) RoleActive() bool { return m.Held() > 0 }

// chargeConnection takes one connection of the ingress role's share for an
// HTTP gateway connection; nil means nothing was charged (no budget) and an
// error that the share is used up. The role is switched on first: a
// connection that reaches an instance is proof that the node plays it, so the
// first one is never refused for want of a switch the budget's owner has not
// flipped yet.
func (m *Manager) chargeConnection() (*rolebudget.Budget, error) {
	b := m.roles.Load()
	if b == nil {
		return nil, nil
	}
	b.Enable(rolebudget.Ingress)
	if err := b.Use(rolebudget.Ingress, rolebudget.Cost{Conns: 1}); err != nil {
		if m.budgetRefusing.CompareAndSwap(false, true) {
			logsub.Changed(logsub.Ingress, "role-budget/http", "a gateway connection is refused: %v (share %d connections, %d in use)", err, b.Share(rolebudget.Ingress).Conns, b.Used(rolebudget.Ingress).Conns)
		}
		return nil, err
	}
	if m.budgetRefusing.CompareAndSwap(true, false) {
		logsub.ClearChanged(logsub.Ingress, "role-budget/http")
	}
	// Past half of the share is worth one line: it says how close the node
	// runs to its quota before anything is refused.
	if used, share := b.Used(rolebudget.Ingress).Conns, b.Share(rolebudget.Ingress).Conns; share > 0 && used*2 > share {
		logsub.Changed(logsub.Ingress, "role-budget/half", "gateway connections are past half of the node budget's share of %d connections", share)
	}
	return b, nil
}
