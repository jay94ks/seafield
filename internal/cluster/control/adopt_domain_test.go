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

// A later export replaces an adopted domain (the same owner only moves the
// record, another owner re-registers it) or removes it. A domain that has
// anything under it, or was not adopted from the digest it names, is refused by
// name and stays.
func TestAdoptDomainReplaceAndRemove(t *testing.T) {
	f := newBackupCore(t)
	f.session.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read, access.ManageRoutes, access.ManageCluster}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	cluster := tree.Owner{Kind: tree.OwnerCluster}
	tenant := tree.Owner{Kind: tree.OwnerTenant, Tenant: "tenant"}
	first := domainAdoption(t, "example.com", cluster, 7)
	f.apply("ad-1", AdoptDomainAction, 0, first, state.Applied)
	point := func(host string) (tree.Point, bool) {
		book, err := f.p.IngressTree(f.s)
		if err != nil {
			t.Fatal(err)
		}
		p, ok := book.Tree.Points[tree.PointID(tree.PointHost, tree.Address{Host: host})]
		return p, ok
	}
	later := func(owner tree.Owner, rev uint64, replaces string) exportbundle.Adoption {
		a := domainAdoption(t, "example.com", owner, rev)
		a.Replaces = replaces
		a.Digest = exportbundle.AdoptionDigest(a)
		return a
	}
	refuse := func(a exportbundle.Adoption, want string) {
		t.Helper()
		if _, r := f.try("admin", AdoptDomainAction, 0, a); r.Code != state.NotMet || !strings.Contains(r.Reason, want) {
			t.Fatalf("code %v reason %q (want %q)", r.Code, r.Reason, want)
		}
	}
	refuse(later(tenant, 9, strings.Repeat("a", 64)), "another export")

	// The same owner under a new revision: only the record moves.
	moved := later(cluster, 9, first.Digest)
	f.apply("ad-2", AdoptDomainAction, 0, moved, state.Applied)
	if p, _ := point("example.com"); p.Adopted == nil || p.Adopted.ExportDigest != moved.Digest || p.Adopted.OldRevision != 9 || p.Owner != cluster {
		t.Fatalf("after the move of the record: %+v", p)
	}
	// Another owner: the domain is registered again under it.
	owned := later(tenant, 11, moved.Digest)
	f.apply("ad-3", AdoptDomainAction, 0, owned, state.Applied)
	if p, _ := point("example.com"); p.Owner != tenant || p.Adopted == nil || p.Adopted.ExportDigest != owned.Digest {
		t.Fatalf("after the new owner: %+v", p)
	}
	// A host mapped under it here: the domain is not replaced or removed.
	book, _ := f.p.IngressTree(f.s)
	lb := tree.SlotValue{Kind: tree.SlotBalance, Entries: []tree.Entry{{Target: tree.Target{Kind: tree.TargetApp, Tenant: "tenant", Name: "shop", Service: "web", Port: 80}}}}
	f.apply("ad-4", IngressTreeChangeAction, book.Roots["tenant"], IngressTreeChange{Scope: "tenant", Ops: []tree.Op{ingressOp(t, tree.OpSlotAdd, "shop.example.com/", lb)}}, state.Applied)
	// The same owner with anything under the domain (the normal state of a
	// domain in use): only the record moves, the route stays.
	same := later(tenant, 12, owned.Digest)
	f.apply("ad-4b", AdoptDomainAction, 0, same, state.Applied)
	if p, _ := point("example.com"); p.Adopted == nil || p.Adopted.ExportDigest != same.Digest || p.Owner != tenant {
		t.Fatalf("after the record move under a route: %+v", p)
	}
	if b, err := f.p.IngressTree(f.s); err != nil || len(b.Tree.Slots) != 1 {
		t.Fatalf("the route after the record move: %v %v", b.Tree.Slots, err)
	}
	// Another owner, or removal, with a route under it: refused, naming it.
	refuse(later(cluster, 13, same.Digest), "shop.example.com")
	gone := exportbundle.Adoption{Kind: "domains", OldID: "example.com", OldRevision: 13, BundleID: "bundle-1", Replaces: same.Digest}
	gone.Digest = exportbundle.AdoptionDigest(gone)
	refuse(gone, "shop.example.com")
	if p, ok := point("example.com"); !ok || p.Owner != tenant {
		t.Fatalf("a refused item changed the domain: %+v %v", p, ok)
	}

	// A domain nothing was added to is removed when the later export drops it.
	plain := domainAdoption(t, "plain.org", cluster, 1)
	f.apply("ad-5", AdoptDomainAction, 0, plain, state.Applied)
	drop := exportbundle.Adoption{Kind: "domains", OldID: "plain.org", OldRevision: 2, BundleID: "bundle-1", Replaces: plain.Digest}
	drop.Digest = exportbundle.AdoptionDigest(drop)
	f.apply("ad-6", AdoptDomainAction, 0, drop, state.Applied)
	if _, ok := point("plain.org"); ok {
		t.Fatal("the removed domain is still there")
	}
	if items, err := f.p.Adopted(f.s, "domains"); err != nil || len(items) != 1 {
		t.Fatalf("adopted domains after the removal: %v %v", items, err)
	}
}
