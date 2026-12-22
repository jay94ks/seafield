// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"github.com/jay94ks/seafield/internal/ingress/l4"
	"github.com/jay94ks/seafield/internal/rolebudget"
)

// SetRoleBudget makes this node's connections count against the budget its
// roles share (internal/rolebudget): every open HTTP gateway connection that
// reaches an ingress takes one connection of the ingress role's share (its
// buffers are the ingress instance's reserved BufferBytes, already counted),
// and every open L4 connection or udp flow takes one connection and its
// buffer bytes, so the roles' shares plus HTTP never pass the node's
// connection quota and ingress buffer budget the budget was made from. nil (the default)
// charges nothing. A connection already open keeps the budget it was admitted
// under.
func (m *Manager) SetRoleBudget(b *rolebudget.Budget) {
	m.roles.Store(b)
	m.l4Mu.Lock()
	defer m.l4Mu.Unlock()
	if m.l4.engine != nil {
		m.l4.engine.SetCharger(m.l4Charger(b))
	}
}

func (m *Manager) l4Charger(b *rolebudget.Budget) l4.Charger {
	if b == nil {
		return nil
	}
	return roleCharger{b}
}

// roleCharger is one unit of the ingress role.
type roleCharger struct{ b *rolebudget.Budget }

func (c roleCharger) Use(bytes int64) error {
	return c.b.Use(rolebudget.Ingress, rolebudget.Cost{Conns: 1, Bytes: bytes})
}
func (c roleCharger) Release(bytes int64) {
	c.b.Release(rolebudget.Ingress, rolebudget.Cost{Conns: 1, Bytes: bytes})
}
