// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/certstore"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// Route host states of a tenant (devel/design/ingress-tree/operations.md).
// The ingress tree holds them: a tenant's host point under a cluster
// domain is Pending until a cluster manager approves it (domain-approve)
// or rejects it (domain-reject, which drops the point).
const (
	HostOpen    = "open"    // the tenant's own domain or an approved host
	HostPending = "pending" // a request waiting for a cluster manager
	HostDenied  = "denied"  // kept for readers; the tree drops a rejected host
)

// HostRequest is one tenant host point waiting for a cluster manager.
type HostRequest struct {
	Tenant, Host string
	State        string
	// Scope and Revision are the tree scope the decision is sent to and
	// its root revision (the decision's Expected).
	Scope       string   `json:",omitempty"`
	Revision    uint64   `json:",omitempty"`
	Apps        []string `json:",omitempty"`
	RequestedBy string   `json:",omitempty"`
	RequestedAt int64    `json:",omitempty"`
	// DecidedBy and DecidedAt stay empty: an approved host is an ordinary
	// point and a rejected one is gone.
	DecidedBy string `json:",omitempty"`
	DecidedAt int64  `json:",omitempty"`
}

// HostRequests lists the Pending host points of tenant (every tenant when
// empty), sorted by tenant and host, with the tree revision.
func (p Policy) HostRequests(s state.State, tenant string) ([]HostRequest, uint64, error) {
	book, err := p.IngressTree(s)
	if err != nil {
		return nil, 0, err
	}
	var out []HostRequest
	for _, pt := range book.Tree.Points {
		if !pt.Pending || pt.Owner.Kind != tree.OwnerTenant || tenant != "" && pt.Owner.Tenant != tenant {
			continue
		}
		scope := ingressScopeOf(pt.Owner)
		r := HostRequest{Tenant: pt.Owner.Tenant, Host: pt.Address.Host, State: HostPending, Scope: scope, Revision: book.Roots[scope]}
		if pt.Request != nil {
			r.RequestedBy, r.RequestedAt = pt.Request.By, pt.Request.At
		}
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b HostRequest) int {
		return strings.Compare(a.Tenant+"\x00"+a.Host, b.Tenant+"\x00"+b.Host)
	})
	return out, book.Revision, nil
}

// TenantDomains lists the domain points tenant owns in the ingress tree,
// sorted, with the tree revision (the tenant-domains read).
func (p Policy) TenantDomains(s state.State, tenant string) ([]string, uint64, error) {
	book, err := p.IngressTree(s)
	if err != nil {
		return nil, 0, err
	}
	var out []string
	for _, pt := range book.Tree.Points {
		if pt.Domain && pt.Owner.Kind == tree.OwnerTenant && pt.Owner.Tenant == tenant {
			out = append(out, pt.Address.Host)
		}
	}
	slices.Sort(out)
	return slices.Compact(out), book.Revision, nil
}

// tenantHosts are the hosts tenant serves: its host points that are not
// waiting. Each covers the names below it (a domain point does; a host
// point's subdomains need their own point, but certificates are matched
// by MatchHost below).
func (p Policy) tenantHosts(s state.State, tenant string) ([]string, error) {
	book, err := p.IngressTree(s)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, pt := range book.Tree.Points {
		if pt.Kind == tree.PointHost && !pt.Pending && pt.Owner.Kind == tree.OwnerTenant && pt.Owner.Tenant == tenant {
			out = append(out, pt.Address.Host)
		}
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// TenantCertificate is what a tenant user sees of a stored certificate
// linked to one of its hosts: names, expiry and link state, never the
// chain, the key or other tenants' names on the same certificate.
type TenantCertificate struct {
	ID                  certstore.ID
	Hosts               []string
	Algorithm, Issuer   string
	NotBefore, NotAfter int64
	State               string
	Links               []certstore.Link `json:",omitempty"`
}

// tenantServes reports whether host is one of tenant's hosts or a name
// below one.
func tenantServes(hosts []string, host string) bool {
	host = strings.TrimPrefix(host, "*.")
	for _, h := range hosts {
		if host == h || strings.HasSuffix(host, "."+h) {
			return true
		}
	}
	return false
}

// TenantCertificates lists the certificates linked to tenant's hosts (its
// ingress tree host points), each with only those links and names, in ID
// order.
func (p Policy) TenantCertificates(s state.State, tenant string, at int64, body CertificateBodies) ([]TenantCertificate, uint64, error) {
	book, public, err := p.CertificateRows(s, at, body)
	if err != nil {
		return nil, 0, err
	}
	hosts, err := p.tenantHosts(s, tenant)
	if err != nil {
		return nil, 0, err
	}
	var out []TenantCertificate
	for _, row := range public {
		if row.State == certstore.StateNoBody {
			continue
		}
		v := TenantCertificate{ID: row.Metadata.ID, Algorithm: row.Metadata.Algorithm, Issuer: row.Metadata.Issuer, NotBefore: row.Metadata.NotBefore, NotAfter: row.Metadata.NotAfter, State: row.State}
		for _, l := range row.Links {
			if tenantServes(hosts, l.Host) {
				v.Links = append(v.Links, l)
			}
		}
		if len(v.Links) == 0 {
			continue
		}
		for _, h := range row.Metadata.Hosts {
			if tenantServes(hosts, h) || slices.ContainsFunc(v.Links, func(l certstore.Link) bool { return certstore.MatchHost(h, l.Host) > 0 }) {
				v.Hosts = append(v.Hosts, h)
			}
		}
		out = append(out, v)
	}
	return out, book.Revision, nil
}

// waitingIngressHosts lists the route hosts of decls that wait for a
// cluster manager: their tree host point is a Pending request. Sorted.
func (p Policy) waitingIngressHosts(s state.State, tenant string, decls []deployment.IngressDeclaration) ([]string, error) {
	if tenant == "" || len(decls) == 0 {
		return nil, nil
	}
	pending, _, err := p.HostRequests(s, tenant)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, d := range decls {
		for _, route := range deployment.IngressRoutes(d) {
			if slices.ContainsFunc(pending, func(r HostRequest) bool { return r.Host == route.Host }) && !slices.Contains(out, route.Host) {
				out = append(out, route.Host)
			}
		}
	}
	slices.Sort(out)
	return out, nil
}

// planIngressDeclarations reads the ingress declarations of plan.
func planIngressDeclarations(plan deployment.Blueprint) []deployment.IngressDeclaration {
	var out []deployment.IngressDeclaration
	for _, step := range plan.Steps() {
		var d deployment.IngressDeclaration
		if step.Kind == "ingress" && json.Unmarshal(step.Goal, &d) == nil {
			out = append(out, d)
		}
	}
	return out
}
