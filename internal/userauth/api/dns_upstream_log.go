// SPDX-License-Identifier: Apache-2.0

package api

import "github.com/jay94ks/seafield/internal/upstreamlog"

// DNSUpstreamStatusQuery reads the upstream DNS status each node keeps in
// memory. Node "" asks every full member. Tenant "" is the cluster view
// (every tenant and the cluster apps, for a cluster reader); otherwise only
// that tenant's apps (its Read).
type DNSUpstreamStatusQuery struct {
	Node   string `json:",omitempty"`
	Tenant string `json:",omitempty"`
}

func (q DNSUpstreamStatusQuery) Valid() bool {
	return len(q.Node) <= 128 && len(q.Tenant) <= 128
}

// DNSUpstreamNodeStatus is one node's rows.
type DNSUpstreamNodeStatus struct {
	Node  string
	Items []upstreamlog.Status
}

// DNSUpstreamStatusReply lists the nodes that answered, by node name.
// Missing names the nodes that did not.
type DNSUpstreamStatusReply struct {
	Nodes   []DNSUpstreamNodeStatus
	Missing []string `json:",omitempty"`
}

// DNSUpstreamFailuresQuery is a page of failure records. Tenant "" is the
// cluster view (every source); App needs a Tenant. Node "" merges every
// full member's records.
type DNSUpstreamFailuresQuery struct {
	Node     string `json:",omitempty"`
	Tenant   string `json:",omitempty"`
	App      string `json:",omitempty"`
	Upstream string `json:",omitempty"`
	Kind     string `json:",omitempty"`
	Since    int64  `json:",omitempty"`
	Until    int64  `json:",omitempty"`
	After    string `json:",omitempty"`
	Limit    int
}

// Log is the store query the query becomes.
func (q DNSUpstreamFailuresQuery) Log() upstreamlog.Query {
	return upstreamlog.Query{Node: q.Node, AllTenants: q.Tenant == "", Tenant: q.Tenant, App: q.App, Upstream: q.Upstream, Kind: q.Kind, Since: q.Since, Until: q.Until, After: q.After, Limit: q.Limit}
}

func (q DNSUpstreamFailuresQuery) Valid() bool { return q.Log().Valid() }

var (
	DNSUpstreamStatusMethod   = Method[DNSUpstreamStatusQuery, DNSUpstreamStatusReply]{Name: "dns-upstream-status"}
	DNSUpstreamFailuresMethod = Method[DNSUpstreamFailuresQuery, upstreamlog.Page]{Name: "dns-upstream-failures"}
)
