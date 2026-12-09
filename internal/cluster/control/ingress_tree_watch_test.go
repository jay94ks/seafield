// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// The change watch names each ingress tree record by its ID, with its
// owner's tenant ("" for a cluster record).
func TestWatchRecordsIngressTree(t *testing.T) {
	f := newBackupCore(t)
	f.session.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read, access.ManageRoutes, access.ManageCluster}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	read := func() WatchRecords {
		t.Helper()
		r, err := f.p.WatchRecords(f.s, IngressTreeKey)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	empty := read()
	f.apply("iw-1", IngressTreeChangeAction, 0, IngressTreeChange{Scope: IngressClusterScope, Ops: []tree.Op{ingressOp(t, tree.OpDomainAdd, "example.com", tree.DomainValue{Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: "tenant"}})}}, state.Applied)
	one := read()
	domain := tree.PointID(tree.PointHost, tree.Address{Host: "example.com"})
	if got := WatchDiff(empty, one); len(got) != 1 || got[0].WatchKey != (WatchKey{Kind: "ingress-point", Tenant: "tenant", Name: domain}) {
		t.Fatal("domain refs", got)
	}
	lb := tree.SlotValue{Kind: tree.SlotBalance, Entries: []tree.Entry{{Target: tree.Target{Kind: tree.TargetApp, Tenant: "tenant", Name: "shop", Service: "web", Port: 80}}}}
	f.apply("iw-2", IngressTreeChangeAction, 1, IngressTreeChange{Scope: "tenant", Ops: []tree.Op{ingressOp(t, tree.OpSlotAdd, "shop.example.com/", lb)}}, state.Applied)
	slot := tree.SlotID(tree.Address{Host: "shop.example.com", Path: "/"}, false, "")
	if got := WatchDiff(one, read()); len(got) != 1 || got[0].WatchKey != (WatchKey{Kind: "ingress-slot", Tenant: "tenant", Name: slot}) {
		t.Fatal("slot refs", got)
	}
}
