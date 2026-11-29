// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
)

// ResourcesQuery selects one page of the resources book. An empty Tenant
// asks for the whole cluster (administrators).
type ResourcesQuery struct {
	Tenant string `json:",omitempty"`
	After  string `json:",omitempty"`
}

func (q ResourcesQuery) Valid() bool {
	return (q.Tenant == "" || lifecycle.ValidID(q.Tenant)) && len(q.After) <= 512
}

// ResourcesPage is one page of resource rows from one committed view: the
// book's root revision (the CAS an operation compares against), the view
// index, the book, network and quota revisions, and the rows.
type ResourcesPage struct {
	RootRevision    uint64
	Index           uint64
	Revision        uint64
	NetworkRevision uint64
	QuotaRevision   uint64
	Items           []control.ResourceEntry
	Next            string `json:",omitempty"`
}

// NetworkDNSNamesQuery names one network of a tenant.
type NetworkDNSNamesQuery struct{ Tenant, Network string }

func (q NetworkDNSNamesQuery) Valid() bool {
	return lifecycle.ValidID(q.Tenant) && (control.NetworkDNSNamesQuery{Network: q.Network}).Valid()
}

// PublicReadParams is the request of every PublicRead method: the tenant
// (empty for the cluster-wide vault and backup-limit reads), the method's
// selectors and the page cursor. Which selectors a method takes is
// control.PublicReadQuery.Valid(method); network-closure has no pages.
type PublicReadParams struct {
	Tenant string `json:",omitempty"`
	Query  control.PublicReadQuery
	After  string `json:",omitempty"`
}

func (p PublicReadParams) ValidFor(method string) bool {
	return control.PublicReadMethod(method) && (p.Tenant == "" || lifecycle.ValidID(p.Tenant)) && p.Query.Valid(method) && len(p.After) <= 512 && (method != "network-closure" || p.After == "")
}

// ResourcesMethod: a tenant page needs Read on it, the whole cluster
// ManageCluster. Managed DNS rows carry their live owner state, checked
// again against a fresh quorum view.
var ResourcesMethod = Method[ResourcesQuery, ResourcesPage]{Name: "resources"}

// NetworkDNSNamesMethod: Policy.NetworkDNSNames checks Read on the tenant.
var NetworkDNSNamesMethod = Method[NetworkDNSNamesQuery, control.NetworkDNSNames]{Name: "network-dns-names"}
