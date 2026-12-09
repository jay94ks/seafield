// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/json"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/eventlog"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

func ingressOp(t *testing.T, op, address string, v any) tree.Op {
	t.Helper()
	o := tree.Op{Op: op, Address: address}
	if v != nil {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		o.Value = raw
	}
	return o
}

func TestIngressTreeBook(t *testing.T) {
	f := newBackupCore(t)
	f.session.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read, access.ManageRoutes, access.ManageCluster}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	if b, err := f.p.IngressTree(f.s); err != nil || b.Revision != 0 || len(b.Tree.Points) != 0 {
		t.Fatal(b, err)
	}
	lb := tree.SlotValue{Kind: tree.SlotBalance, Entries: []tree.Entry{{Target: tree.Target{Kind: tree.TargetApp, Tenant: "tenant", Name: "shop", Service: "web", Port: 80}}}}
	// The cluster registers a domain for the tenant.
	f.apply("it-1", IngressTreeChangeAction, 0, IngressTreeChange{Scope: IngressClusterScope, Ops: []tree.Op{ingressOp(t, tree.OpDomainAdd, "example.com", tree.DomainValue{Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: "tenant"}})}}, state.Applied)
	before := f.s
	// The domain point belongs to the tenant, so the tenant root is now 1.
	f.apply("it-2", IngressTreeChangeAction, 1, IngressTreeChange{Scope: "tenant", Ops: []tree.Op{ingressOp(t, tree.OpSlotAdd, "shop.example.com/", lb)}}, state.Applied)
	b, err := f.p.IngressTree(f.s)
	if err != nil || b.Revision != 2 || b.Roots["tenant"] != 2 || b.Roots[IngressClusterScope] != 0 || len(b.Tree.Slots) != 1 {
		t.Fatal(b, err)
	}
	// A stale scope root, an empty change and an ACME op on the wrong action are refused.
	f.apply("it-3", IngressTreeChangeAction, 1, IngressTreeChange{Scope: "tenant", Ops: []tree.Op{ingressOp(t, tree.OpSlotRemove, "shop.example.com/", nil)}}, state.ConditionFailed)
	f.apply("it-4", IngressTreeChangeAction, 2, IngressTreeChange{Scope: "tenant"}, state.Invalid)
	f.apply("it-5", IngressTreeChangeAction, 0, IngressTreeChange{Scope: IngressClusterScope, Ops: []tree.Op{ingressOp(t, tree.OpACMEReserve, "shop.example.com", nil)}}, state.ConditionFailed)
	// The cluster scope never moved, so a cluster change at 0 applies.
	f.apply("it-6", IngressACMEAction, 0, IngressTreeChange{Scope: IngressClusterScope, Ops: []tree.Op{ingressOp(t, tree.OpACMEReserve, "shop.example.com", nil)}}, state.Applied)
	// Slot control is checked against the slot's own revision.
	slot := tree.SlotID(tree.Address{Host: "shop.example.com", Path: "/"}, false, "")
	off := tree.Op{Op: tree.OpEnable, Slot: slot, Value: json.RawMessage(`{"On":false}`)}
	f.apply("it-7", IngressSlotControlAction, 1, IngressTreeChange{Scope: "tenant", Slot: slot, Ops: []tree.Op{off}}, state.ConditionFailed)
	f.apply("it-8", IngressSlotControlAction, 2, IngressTreeChange{Scope: "tenant", Slot: slot, Ops: []tree.Op{off}}, state.Applied)
	f.apply("it-9", IngressSlotControlAction, 4, IngressTreeChange{Scope: "tenant", Slot: slot, Ops: []tree.Op{ingressOp(t, tree.OpSlotRemove, "shop.example.com/", nil)}}, state.ConditionFailed)
	b, _ = f.p.IngressTree(f.s)
	if !b.Tree.Slots[slot].Off || b.Revision != 4 {
		t.Fatal(b.Tree.Slots[slot], b.Revision)
	}
	// Holds take the slot's route manager (checked on the node, no Raft).
	if err := f.p.AuthorizeIngressSlotHold(f.s, f.session, 2, slot); err != nil {
		t.Fatal(err)
	}
	// Events and plan.
	var kinds []string
	var detail eventlog.Detail
	if err := ingressTreeEvents(f.p, before, f.s, func(kind, _ string, _ eventlog.Target, d eventlog.Detail) { kinds, detail = append(kinds, kind), d }); err != nil || len(kinds) != 1 || kinds[0] != "ingress-tree-changed" || detail.ToVersion != 4 {
		t.Fatal(kinds, detail, err)
	}
	_, _, err = f.p.PlanIngressTree(f.s, f.session, 2, IngressTreeChangeAction, IngressTreeChange{Scope: "tenant", Ops: []tree.Op{ingressOp(t, tree.OpSlotAdd, "elsewhere.org/", lb)}}, 4)
	if IngressTreeCode(err) != string(tree.CodeDomainUnknown) {
		t.Fatal(err)
	}
	// A tenant session needs route management on its tenant.
	f.session.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	if f.p.AuthorizeIngressSlotHold(f.s, f.session, 2, slot) == nil {
		t.Fatal("read-only session may hold a slot")
	}
	f.apply("it-10", IngressTreeChangeAction, 4, IngressTreeChange{Scope: "tenant", Ops: []tree.Op{ingressOp(t, tree.OpSlotRemove, "shop.example.com/", nil)}}, state.Forbidden)
	v, err := f.p.ReadIngressTree(f.s, f.session, 2, "tenant")
	if err != nil || len(v.Tree.Slots) != 1 || v.Roots["tenant"] != 4 {
		t.Fatal(v, err)
	}
	// Removing the tenant drops its records.
	users, _ := f.p.Catalog(f.s)
	if writes, code := ingressTreeTenantGone(f.p, f.s, users); code != state.Applied || len(writes) != 0 {
		t.Fatal(code, writes)
	}
	if writes, code := ingressTreeTenantGone(f.p, f.s, access.Catalog{}); code != state.Applied || len(writes) == 0 {
		t.Fatal(code)
	}
}

// A tenant's request for a host under a cluster domain records who asked
// and when, for the approval queue.
func TestIngressDomainRequestRecordsAsker(t *testing.T) {
	f := newBackupCore(t)
	f.session.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read, access.ManageRoutes, access.ManageCluster}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	f.apply("dr-1", IngressTreeChangeAction, 0, IngressTreeChange{Scope: IngressClusterScope, Ops: []tree.Op{ingressOp(t, tree.OpDomainAdd, "corp.com", tree.DomainValue{})}}, state.Applied)
	f.apply("dr-2", IngressTreeChangeAction, 0, IngressTreeChange{Scope: "tenant", Ops: []tree.Op{ingressOp(t, tree.OpDomainRequest, "shop.corp.com", nil)}}, state.Applied)
	b, err := f.p.IngressTree(f.s)
	if err != nil {
		t.Fatal(err)
	}
	p := b.Tree.Points[tree.PointID(tree.PointHost, tree.Address{Host: "shop.corp.com"})]
	if !p.Pending || p.Request == nil || p.Request.By != f.session.User || p.Request.At <= 0 {
		t.Fatalf("pending request: %+v", p)
	}
}
