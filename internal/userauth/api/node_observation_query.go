// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
)

// NodeObservationQuery selects one page of node-summary, node-disks or
// mesh-links. An empty Tenant asks for the whole cluster (administrators);
// Node narrows the page to one server.
type NodeObservationQuery struct {
	Tenant string `json:",omitempty"`
	Node   string `json:",omitempty"`
	After  string `json:",omitempty"`
}

func (q NodeObservationQuery) Valid() bool {
	return validObservationSelector(q.Tenant, q.Node, q.After)
}

// NodeTenantUsageQuery selects one page of a server's per-tenant usage.
type NodeTenantUsageQuery struct {
	Node  string
	After string `json:",omitempty"`
}

func (q NodeTenantUsageQuery) Valid() bool {
	return q.Node != "" && validObservationSelector("", q.Node, q.After)
}

func validObservationSelector(tenant, node, after string) bool {
	return (tenant == "" || lifecycle.ValidID(tenant)) && (node == "" || lifecycle.ValidID(node)) && len(after) <= 512
}

var NodeSummaryMethod = Method[NodeObservationQuery, control.NodeSummaryPage]{Name: "node-summary"}

var NodeDisksMethod = Method[NodeObservationQuery, control.NodeDisksPage]{Name: "node-disks"}

var NodeTenantUsageMethod = Method[NodeTenantUsageQuery, control.NodeTenantPage]{Name: "node-tenant-usage"}

var MeshLinksMethod = Method[NodeObservationQuery, control.MeshLinksPage]{Name: "mesh-links"}
