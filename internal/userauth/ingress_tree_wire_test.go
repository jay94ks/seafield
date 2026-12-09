// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// The ingress tree read and plan over the fixture's real loopback SFCP and
// SDK Raft: a tree refusal comes back as the reply's Code, a scope the
// session may not read or change as denied.
func TestIngressTreeQueriesActualWire(t *testing.T) {
	f := newVolumeFileWireFixture(t)
	if err := f.service.Serve(); err != nil {
		t.Fatal(err)
	}
	for !f.engines[0].IsLeader() {
		_ = f.engines[1].TransferLeadership(f.ctx, f.peers[0].ID, f.peers[0].Endpoint)
		if f.ctx.Err() != nil {
			t.Fatal(f.ctx.Err())
		}
		time.Sleep(50 * time.Millisecond)
	}
	r, err := f.client.IngressTree(f.ctx, f.peers[0], f.session, control.IngressClusterScope)
	if err != nil || r.View.Schema != 1 || len(r.View.Tree.Slots) != 0 {
		t.Fatal("cluster tree", r, err)
	}
	value, _ := json.Marshal(tree.SlotValue{Kind: tree.SlotBalance})
	change := control.IngressTreeChange{Scope: control.IngressClusterScope, Ops: []tree.Op{{Op: tree.OpSlotAdd, Address: "shop.example.com/api", Value: value}}}
	plan, err := f.client.IngressTreePlan(f.ctx, f.peers[0], f.session, control.IngressTreeChangeAction, change, 0)
	if err != nil || plan.Code != string(tree.CodeDomainUnknown) || plan.At != "shop.example.com/api" || len(plan.Changed) != 0 {
		t.Fatal("slot without a domain", plan, err)
	}
	domain, _ := json.Marshal(tree.DomainValue{Owner: tree.Owner{Kind: tree.OwnerCluster}})
	change.Ops = append([]tree.Op{{Op: tree.OpDomainAdd, Address: "example.com", Value: domain}}, change.Ops...)
	if plan, err = f.client.IngressTreePlan(f.ctx, f.peers[0], f.session, control.IngressTreeChangeAction, change, 0); err != nil || plan.Code != "" || plan.Revision != 1 || len(plan.Changed) != 2 {
		t.Fatal("domain and slot", plan, err)
	}
	if plan, err = f.client.IngressTreePlan(f.ctx, f.peers[0], f.session, control.IngressTreeChangeAction, change, 7); err != nil || plan.Code != string(tree.CodeStale) {
		t.Fatal("stale expected", plan, err)
	}

	f.session.Scopes = []access.Scope{{Tenant: "tenant", Actions: []access.Action{access.Read}}}
	f.session.Signature = ed25519.Sign(f.nodes[0].Private, access.SessionBytes(f.session))
	if r, err = f.client.IngressTree(f.ctx, f.peers[0], f.session, "tenant"); err != nil || len(r.View.Tree.Points) != 0 {
		t.Fatal("tenant tree", r, err)
	}
	var refused *Error
	if _, err = f.client.IngressTree(f.ctx, f.peers[0], f.session, control.IngressClusterScope); !errors.As(err, &refused) || refused.Code != "denied" {
		t.Fatal("cluster tree with tenant read", err)
	}
	change.Scope = "tenant"
	if _, err = f.client.IngressTreePlan(f.ctx, f.peers[0], f.session, control.IngressTreeChangeAction, change, 0); !errors.As(err, &refused) || refused.Code != "denied" {
		t.Fatal("tenant change with read only", err)
	}
	if _, err = f.client.IngressTree(f.ctx, f.peers[0], f.session, "Bad Scope"); err == nil {
		t.Fatal("bad scope", err)
	}
}
