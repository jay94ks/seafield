// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"

	"github.com/jay94ks/seafield/internal/rolebudget"
	"github.com/jay94ks/seafield/internal/tenancy"
)

type fakeIngressRole struct {
	budget *rolebudget.Budget
	active bool
}

func (f *fakeIngressRole) SetRoleBudget(b *rolebudget.Budget) { f.budget = b }
func (f *fakeIngressRole) RoleActive() bool                   { return f.active }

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

// The first pass makes the one budget and hands it to the ingress manager; a
// lone role has the whole quota.
func TestRoleBudgetIsMadeOnceAndHandedToIngress(t *testing.T) {
	var st roleBudgetState
	ing := &fakeIngressRole{active: true}
	st.apply(ing, 10, 1000)
	if ing.budget == nil || ing.budget != st.budget {
		t.Fatal("the budget was not handed to the ingress manager")
	}
	if got := ing.budget.Share(rolebudget.Ingress); got != (rolebudget.Cost{Conns: 10, Bytes: 1000}) {
		t.Fatalf("a lone role has %+v", got)
	}
	first := st.budget
	st.apply(ing, 10, 1000)
	if st.budget != first {
		t.Fatal("a second pass made another budget")
	}
}

// The totals follow the node quota with the budget kept (what is open stays
// counted and is never cut), and a node that holds no instance gives its
// share back.
func TestRoleBudgetTotalsFollowTheQuotaAndTheRoleFollowsTheNode(t *testing.T) {
	var st roleBudgetState
	ing := &fakeIngressRole{active: true}
	st.apply(ing, 10, 1000)
	b := st.budget
	for range 8 {
		if err := b.Use(rolebudget.Ingress, rolebudget.Cost{Conns: 1}); err != nil {
			t.Fatal(err)
		}
	}
	st.apply(ing, 4, 400)
	if st.budget != b || b.Used(rolebudget.Ingress).Conns != 8 {
		t.Fatal("a quota change replaced the budget or dropped the use")
	}
	if got := b.Share(rolebudget.Ingress); got != (rolebudget.Cost{Conns: 4, Bytes: 400}) {
		t.Fatalf("share after the quota change %+v", got)
	}
	if err := b.Use(rolebudget.Ingress, rolebudget.Cost{Conns: 1}); err == nil {
		t.Fatal("new use passed the shrunk share")
	}
	ing.active = false
	st.apply(ing, 4, 400)
	if got := b.Share(rolebudget.Ingress); got != (rolebudget.Cost{}) {
		t.Fatalf("a node with no instance still has a share: %+v", got)
	}
	ing.active = true
	st.apply(ing, 4, 400)
	if got := b.Share(rolebudget.Ingress); got.Conns != 4 {
		t.Fatalf("the share did not come back: %+v", got)
	}
}
