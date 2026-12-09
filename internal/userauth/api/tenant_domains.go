// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
)

// TenantDomainsQuery reads the domains one tenant owns.
type TenantDomainsQuery struct{ Tenant string }

func (q TenantDomainsQuery) Valid() bool { return lifecycle.ValidID(q.Tenant) }

// TenantDomainsReply is the reply of tenant-domains: the domain points the
// tenant owns in the ingress tree, sorted, at the tree revision.
type TenantDomainsReply struct {
	Revision     uint64
	Domains      []string `json:",omitempty"`
	RootRevision uint64
}

// TenantDomainsMethod lets a tenant user (read, deploy or routes on that
// tenant) see its own domains; the whole list stays system-admin only
// (certificates). devel/design/tenant-domains.md.
var TenantDomainsMethod = Method[TenantDomainsQuery, TenantDomainsReply]{Name: "tenant-domains"}

// HostRequestsQuery reads the route hosts under cluster-level domains: of one
// tenant (its read, deploy or routes users), or of every tenant when Tenant
// is empty (system administrators).
type HostRequestsQuery struct {
	Tenant string `json:",omitempty"`
}

func (q HostRequestsQuery) Valid() bool { return q.Tenant == "" || lifecycle.ValidID(q.Tenant) }

// HostRequestsReply lists the Pending tenant host points at the ingress tree
// revision; each request carries the scope root revision its decision
// (ingress-tree-change domain-approve/domain-reject) compares against.
type HostRequestsReply struct {
	Revision     uint64
	Requests     []control.HostRequest `json:",omitempty"`
	RootRevision uint64
}

var HostRequestsMethod = Method[HostRequestsQuery, HostRequestsReply]{Name: "ingress-host-requests"}

// TenantCertificatesReply lists the public facts of certificates linked to
// one tenant's hosts.
type TenantCertificatesReply struct {
	Revision     uint64
	Certificates []control.TenantCertificate `json:",omitempty"`
	RootRevision uint64
}

// TenantCertificatesMethod: a tenant user (read, deploy or routes) reads the
// certificates serving its own domains and approved hosts. Uploads, ACME and
// keys stay system-admin only.
var TenantCertificatesMethod = Method[TenantDomainsQuery, TenantCertificatesReply]{Name: "tenant-certificates"}
