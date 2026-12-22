// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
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
