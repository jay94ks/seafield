// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

func domainAdoption(t *testing.T, host string, owner tree.Owner, rev uint64) exportbundle.Adoption {
	t.Helper()
	value, err := json.Marshal(tree.DomainValue{Owner: owner})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(tree.Op{Op: tree.OpDomainAdd, Address: host, Value: value})
	if err != nil {
		t.Fatal(err)
	}
	a := exportbundle.Adoption{Kind: "domains", OldID: host, OldRevision: rev, BundleID: "bundle-1", Data: data}
	a.Digest = exportbundle.AdoptionDigest(a)
	return a
}

// adopt-domain registers a domain with its owner and provenance in the ingress
// tree, behaves as an ordinary domain afterwards, says "already" for the same
// export, and refuses by name: a host that is a point, a tenant not adopted
// yet, a host under a registered domain.
func TestAdoptDomain(t *testing.T) {
	f := newBackupCore(t)
	f.session.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read, access.ManageRoutes, access.ManageCluster}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	owner := tree.Owner{Kind: tree.OwnerTenant, Tenant: "tenant"}
	a := domainAdoption(t, "example.com", owner, 7)
	f.apply("ad-1", AdoptDomainAction, 0, a, state.Applied)
	book, err := f.p.IngressTree(f.s)
	if err != nil {
		t.Fatal(err)
	}
	point := book.Tree.Points[tree.PointID(tree.PointHost, tree.Address{Host: "example.com"})]
	if !point.Domain || point.Owner != owner || point.Adopted == nil || point.Adopted.ExportDigest != a.Digest || point.Adopted.OldID != "example.com" || point.Adopted.OldRevision != 7 {
		t.Fatalf("adopted domain: %+v", point)
	}
	items, err := f.p.Adopted(f.s, "domains")
	if err != nil || len(items) != 1 || items["example.com"] != (AdoptedItem{Digest: a.Digest, NewID: "example.com"}) {
		t.Fatalf("adopted domains: %v %v", items, err)
	}
	// An adopted domain is an ordinary one: its tenant maps a host under it.
	lb := tree.SlotValue{Kind: tree.SlotBalance, Entries: []tree.Entry{{Target: tree.Target{Kind: tree.TargetApp, Tenant: "tenant", Name: "shop", Service: "web", Port: 80}}}}
	f.apply("ad-2", IngressTreeChangeAction, book.Roots["tenant"], IngressTreeChange{Scope: "tenant", Ops: []tree.Op{ingressOp(t, tree.OpSlotAdd, "shop.example.com/", lb)}}, state.Applied)
	if _, r := f.try("admin", AdoptDomainAction, 0, a); r.Code != state.NotMet || !strings.Contains(r.Reason, "already adopted") {
		t.Fatalf("the same export again: %v %q", r.Code, r.Reason)
	}
	other := domainAdoption(t, "example.com", tree.Owner{Kind: tree.OwnerCluster}, 7)
	if _, r := f.try("admin", AdoptDomainAction, 0, other); r.Code != state.NotMet || !strings.Contains(r.Reason, "already a host") {
		t.Fatalf("other content under the host: %v %q", r.Code, r.Reason)
	}
	ghost := domainAdoption(t, "ghost.org", tree.Owner{Kind: tree.OwnerTenant, Tenant: "ghost"}, 1)
	if _, r := f.try("admin", AdoptDomainAction, 0, ghost); r.Code != state.NotMet || !strings.Contains(r.Reason, "tenant ghost") {
		t.Fatalf("a tenant not adopted: %v %q", r.Code, r.Reason)
	}
	under := domainAdoption(t, "www.example.com", tree.Owner{Kind: tree.OwnerCluster}, 1)
	if _, r := f.try("admin", AdoptDomainAction, 0, under); r.Code != state.NotMet || !strings.Contains(r.Reason, "registered domain") {
		t.Fatalf("a host under a registered domain: %v %q", r.Code, r.Reason)
	}
	// A domain added the ordinary way is never taken over.
	f.apply("ad-3", IngressTreeChangeAction, 0, IngressTreeChange{Scope: IngressClusterScope, Ops: []tree.Op{ingressOp(t, tree.OpDomainAdd, "plain.org", tree.DomainValue{Owner: tree.Owner{Kind: tree.OwnerCluster}})}}, state.Applied)
	if _, r := f.try("admin", AdoptDomainAction, 0, domainAdoption(t, "plain.org", tree.Owner{Kind: tree.OwnerCluster}, 1)); r.Code != state.NotMet || !strings.Contains(r.Reason, "already a host") {
		t.Fatalf("an ordinary domain: %v %q", r.Code, r.Reason)
	}
	// Only the system administrator re-registers; a route manager does not.
	f.session.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read, access.ManageRoutes}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	if _, r := f.try("admin", AdoptDomainAction, 0, domainAdoption(t, "late.org", tree.Owner{Kind: tree.OwnerCluster}, 1)); r.Code == state.Applied {
		t.Fatal("a route manager adopted a domain")
	}
}
