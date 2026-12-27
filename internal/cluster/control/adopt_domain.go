// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"maps"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// AdoptDomainAction registers a domain of the ingress tree from an export of an
// older cluster (next-version/adopt-command.md). Its payload is
// exportbundle.Adoption whose Data is the tree op domain-add the old cluster's
// domain amounts to; the book is the ingress tree's.
const AdoptDomainAction = "adopt-domain"

// adoptDomain is the adopt-domain reduction. It never takes over a host that
// is a point already (ADOPT_EXISTS); the same export digest again is
// ADOPT_ALREADY. A tenant owner has to be adopted first, and the tree's own
// rules (a host under a registered domain, a pattern) refuse by name.
func (p Policy) adoptDomain(s state.State, c access.Catalog, op UserOperation, book IngressTreeState) (map[string][]byte, state.Code) {
	refuse := func(code, reason string) (map[string][]byte, state.Code) {
		return state.RefuseCode(code, reason)
	}
	a, refused, code := adoptionOf(op.Change, "domains")
	if code != state.Applied {
		return refused, code
	}
	if a.Replaces != "" {
		return p.adoptDomainAgain(s, c, op, book, a)
	}
	var o tree.Op
	var value tree.DomainValue
	if !strictAdoptData(a.Data, &o) || o.Op != tree.OpDomainAdd || o.Address != a.OldID || json.Unmarshal(o.Value, &value) != nil {
		return refuse(AdoptDigestMismatch, "adopt domains: the item's data is not the domain "+a.OldID)
	}
	at, err := tree.ParseAddress(o.Address)
	if err != nil || at.Host == "" || at.Host != o.Address {
		return refuse(AdoptDigestMismatch, "adopt domains: "+a.OldID+" is not a host")
	}
	id := tree.PointID(tree.PointHost, tree.Address{Host: at.Host})
	if old, exists := book.Tree.Points[id]; exists {
		if old.Adopted != nil && old.Adopted.ExportDigest == a.Digest {
			return refuse(AdoptAlready, "adopt domains: the domain "+a.OldID+" is already adopted from this export")
		}
		return refuse(AdoptExists, "adopt domains: "+a.OldID+" is already a host of the ingress tree")
	}
	if value.Owner.Kind == tree.OwnerTenant {
		if t, ok := c.Tenant(value.Owner.Tenant); !ok || t.Phase == access.TenantDeleted {
			return refuse(AdoptCheckRefused, "adopt domains: the tenant "+value.Owner.Tenant+" that owns "+a.OldID+" is not adopted yet")
		}
	} else if value.Owner.Kind != "" && value.Owner.Kind != tree.OwnerCluster {
		return refuse(AdoptCheckRefused, "adopt domains: the owner of "+a.OldID+" is neither the cluster nor a tenant")
	}
	change := IngressTreeChange{Scope: IngressClusterScope, Ops: []tree.Op{{Op: tree.OpDomainAdd, Address: at.Host, Value: o.Value}}}
	after, err := ApplyIngressBook(book, IngressTreeChangeAction, change, book.Roots[IngressClusterScope], op.Session.User, op.At, p.ingressEnv(s))
	if err != nil {
		p.note("the domain adoption is refused: " + err.Error())
		return refuse(AdoptCheckRefused, "adopt domains: the ingress tree does not take "+a.OldID+" (it lies under a registered domain, or is not a valid domain)")
	}
	point, ok := after.Tree.Points[id]
	if !ok || !point.Domain {
		return nil, state.Invalid
	}
	point.Adopted = &tree.Adopted{ExportDigest: a.Digest, OldID: a.OldID, OldRevision: a.OldRevision}
	after.Tree.Points[id] = point
	after.Last.Origin = op
	return p.writeIngressTree(s, after)
}

// AdoptedDomains lists the domains registered from an export, by old ID (the
// host).
func (p Policy) AdoptedDomains(s state.State) (map[string]AdoptedItem, error) {
	out := map[string]AdoptedItem{}
	book, err := p.IngressTree(s)
	if err != nil {
		return nil, err
	}
	for _, pt := range book.Tree.Points {
		if pt.Adopted != nil {
			out[pt.Adopted.OldID] = AdoptedItem{Digest: pt.Adopted.ExportDigest, NewID: pt.Address.Host}
		}
	}
	return out, nil
}

// adoptDomainAgain is adopt-domain for an item of a later export (Replaces is
// the digest the domain was adopted from): the domain is replaced by what the
// later export says, or removed when it carries no data. Only a domain as the
// adoption left it is taken: one that carries anything else (a certificate, an
// alias, a port, a placement, an on/off state) or has any point or slot under
// it (a host a tenant requested or was delegated, a route) was changed here and
// is refused by name; removing it would drop those too.
func (p Policy) adoptDomainAgain(s state.State, c access.Catalog, op UserOperation, book IngressTreeState, a exportbundle.Adoption) (map[string][]byte, state.Code) {
	refuse := func(code, reason string) (map[string][]byte, state.Code) { return state.RefuseCode(code, reason) }
	host := a.OldID
	id := tree.PointID(tree.PointHost, tree.Address{Host: host})
	cur, exists := book.Tree.Points[id]
	switch {
	case !exists || !cur.Domain || cur.Adopted == nil || cur.Adopted.OldID != a.OldID:
		return refuse(AdoptCheckRefused, "adopt domains: "+a.OldID+" is not an adopted domain here")
	case cur.Adopted.ExportDigest == a.Digest && len(a.Data) > 0:
		return refuse(AdoptAlready, "adopt domains: the domain "+a.OldID+" is already adopted from this export")
	case cur.Adopted.ExportDigest != a.Replaces:
		return refuse(AdoptCheckRefused, "adopt domains: "+a.OldID+" was adopted from another export than the one it replaces")
	}
	ops := []tree.Op{{Op: tree.OpDomainRemove, Address: host}}
	if len(a.Data) > 0 {
		var o tree.Op
		var value tree.DomainValue
		if !strictAdoptData(a.Data, &o) || o.Op != tree.OpDomainAdd || o.Address != a.OldID || json.Unmarshal(o.Value, &value) != nil {
			return refuse(AdoptDigestMismatch, "adopt domains: the item's data is not the domain "+a.OldID)
		}
		if value.Owner.Kind == tree.OwnerTenant {
			if t, ok := c.Tenant(value.Owner.Tenant); !ok || t.Phase == access.TenantDeleted {
				return refuse(AdoptCheckRefused, "adopt domains: the tenant "+value.Owner.Tenant+" that owns "+a.OldID+" is not adopted yet")
			}
		} else if value.Owner.Kind != "" && value.Owner.Kind != tree.OwnerCluster {
			return refuse(AdoptCheckRefused, "adopt domains: the owner of "+a.OldID+" is neither the cluster nor a tenant")
		}
		if want := value.Owner; want.Kind == "" || want == cur.Owner {
			// The same domain under another digest: only the record moves.
			cur.Adopted = &tree.Adopted{ExportDigest: a.Digest, OldID: a.OldID, OldRevision: a.OldRevision}
			book.Tree.Points[id] = cur
			// It is a change like any other: the revision moves and Last is
			// this change's own (a previous Auto sync or routable advance in
			// Last would give the book two origins).
			next := book.Revision + 1
			roots := maps.Clone(book.Roots)
			if roots == nil {
				roots = map[string]uint64{}
			}
			for _, o := range ingressOwners(book.Tree, book.Tree, id) {
				roots[ingressScopeOf(o)] = next
			}
			book.Revision, book.Roots = next, roots
			book.Last = &IngressTreeLast{Origin: op, From: next - 1, To: next, Changed: []string{id}}
			return p.writeIngressTree(s, book)
		}
		ops = append(ops, tree.Op{Op: tree.OpDomainAdd, Address: host, Value: o.Value})
	}
	if what := book.Tree.DomainTouched(cur); what != "" {
		return refuse(AdoptCheckRefused, "adopt domains: "+a.OldID+" cannot be "+map[bool]string{true: "given another owner", false: "removed"}[len(a.Data) > 0]+": "+what+" lies under it (set or made here); change that first, then import again")
	}
	after, err := ApplyIngressBook(book, IngressTreeChangeAction, IngressTreeChange{Scope: IngressClusterScope, Ops: ops}, book.Roots[IngressClusterScope], op.Session.User, op.At, p.ingressEnv(s))
	if err != nil {
		p.note("the domain replacement is refused: " + err.Error())
		return refuse(AdoptCheckRefused, "adopt domains: the ingress tree does not take the change of "+a.OldID)
	}
	if len(a.Data) > 0 {
		point, ok := after.Tree.Points[id]
		if !ok || !point.Domain {
			return nil, state.Invalid
		}
		point.Adopted = &tree.Adopted{ExportDigest: a.Digest, OldID: a.OldID, OldRevision: a.OldRevision}
		after.Tree.Points[id] = point
	}
	after.Last.Origin = op
	return p.writeIngressTree(s, after)
}
