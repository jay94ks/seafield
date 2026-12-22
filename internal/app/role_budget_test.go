// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/rolebudget"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/tenancy"
)

type fakeIngressRole struct {
	budget *rolebudget.Budget
	active bool
}

func (f *fakeIngressRole) SetRoleBudget(b *rolebudget.Budget) { f.budget = b }
func (f *fakeIngressRole) RoleActive() bool                   { return f.active }

type fakeFlowTable struct{ charger sfcp.FlowCharger }

func (f *fakeFlowTable) SetFlowCharger(c sfcp.FlowCharger) { f.charger = c }

func TestNodeBudgetTotalsAreTheNodeQuotaOrANewNodesLimit(t *testing.T) {
	c, b := nodeBudgetTotals(tenancy.NodeLimit{MaxIngressConnections: 100, IngressBufferBytes: 1 << 20}, true)
	if c != 100 || b != 1<<20 {
		t.Fatalf("%d %d", c, b)
	}
	for _, found := range []bool{false, true} {
		c, b = nodeBudgetTotals(tenancy.NodeLimit{}, found)
		if c != int64(tenancy.NewNodeLimit.MaxIngressConnections) || b != int64(tenancy.NewNodeLimit.IngressBufferBytes) {
			t.Fatalf("found=%v: %d %d", found, c, b)
		}
	}
}

// The startup path hands the one budget to the ingress manager and to the
// flow table, so both are charged to the same totals.
func TestRoleBudgetIsSharedByIngressAndTheFlowTable(t *testing.T) {
	var st roleBudgetState
	ing, flows := &fakeIngressRole{active: true}, &fakeFlowTable{}
	st.apply(budgetRoles{ingress: ing, flows: flows}, 10, 1000, true)
	if ing.budget == nil || flows.charger == nil || ing.budget != st.budget {
		t.Fatal("the budget was not handed to both holders")
	}
	// Both roles on: an equal share of both units each.
	if got := ing.budget.Share(rolebudget.Ingress); got != (rolebudget.Cost{Conns: 5, Bytes: 500}) {
		t.Fatalf("ingress share %+v", got)
	}
	// A relayed flow is charged on the relay's share in both units.
	if err := flows.charger.Use(400); err != nil {
		t.Fatal(err)
	}
	if got := ing.budget.Used(rolebudget.Relay); got != (rolebudget.Cost{Conns: 1, Bytes: 400}) {
		t.Fatalf("relay used %+v", got)
	}
	// Bytes past the relay's share refuse the flow though connections remain.
	if err := flows.charger.Use(200); !errors.Is(err, rolebudget.ErrOverShare) {
		t.Fatalf("a flow past the byte share was admitted: %v", err)
	}
	flows.charger.Release(400)
	if got := ing.budget.Used(rolebudget.Relay); got != (rolebudget.Cost{}) {
		t.Fatalf("relay still holds %+v", got)
	}
}

// One role gets the whole quota, so a node that plays one role behaves as it
// did; turning a second role on only stops new use until the count falls.
func TestSecondRoleDoesNotCutWhatIsOpen(t *testing.T) {
	var st roleBudgetState
	ing, flows := &fakeIngressRole{active: true}, &fakeFlowTable{}
	st.apply(budgetRoles{ingress: ing, flows: flows}, 10, 1000, false)
	if got := st.budget.Share(rolebudget.Ingress); got != (rolebudget.Cost{Conns: 10, Bytes: 1000}) {
		t.Fatalf("a lone role has %+v", got)
	}
	if err := flows.charger.Use(10); !errors.Is(err, rolebudget.ErrRoleOff) {
		t.Fatalf("a node no permit names relayed a flow: %v", err)
	}
	for i := 0; i < 8; i++ {
		if err := st.budget.Use(rolebudget.Ingress, rolebudget.Cost{Conns: 1, Bytes: 100}); err != nil {
			t.Fatal(err)
		}
	}
	// A permit now names the node: the ingress share falls to 5, 8 stay open.
	st.apply(budgetRoles{ingress: ing, flows: flows}, 10, 1000, true)
	if got := st.budget.Used(rolebudget.Ingress); got.Conns != 8 {
		t.Fatalf("an open connection was cut: %+v", got)
	}
	if err := st.budget.Use(rolebudget.Ingress, rolebudget.Cost{Conns: 1}); !errors.Is(err, rolebudget.ErrOverShare) {
		t.Fatalf("new use passed the shrunk share: %v", err)
	}
	// The relay still has its own share and takes none of the ingress use.
	if err := flows.charger.Use(100); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		st.budget.Release(rolebudget.Ingress, rolebudget.Cost{Conns: 1, Bytes: 100})
	}
	if err := st.budget.Use(rolebudget.Ingress, rolebudget.Cost{Conns: 1, Bytes: 100}); err != nil {
		t.Fatalf("new use is still refused after the count fell: %v", err)
	}
}

// The totals follow the node quota with the budget kept (what is open stays
// counted), and a node that stops serving ingress gives its share back.
func TestRoleBudgetTotalsFollowTheQuotaAndRolesFollowTheNode(t *testing.T) {
	var st roleBudgetState
	ing, flows := &fakeIngressRole{active: true}, &fakeFlowTable{}
	st.apply(budgetRoles{ingress: ing, flows: flows}, 10, 1000, true)
	b := st.budget
	if err := b.Use(rolebudget.Ingress, rolebudget.Cost{Conns: 2}); err != nil {
		t.Fatal(err)
	}
	st.apply(budgetRoles{ingress: ing, flows: flows}, 20, 4000, true)
	if st.budget != b || b.Used(rolebudget.Ingress).Conns != 2 {
		t.Fatal("a quota change replaced the budget or dropped the use")
	}
	if got := b.Share(rolebudget.Ingress); got != (rolebudget.Cost{Conns: 10, Bytes: 2000}) {
		t.Fatalf("share after the quota change %+v", got)
	}
	ing.active = false
	st.apply(budgetRoles{ingress: ing, flows: flows}, 20, 4000, true)
	if got := b.Share(rolebudget.Relay); got != (rolebudget.Cost{Conns: 20, Bytes: 4000}) {
		t.Fatalf("relay did not get the share back: %+v", got)
	}
}
