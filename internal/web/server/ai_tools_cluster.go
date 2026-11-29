// SPDX-License-Identifier: Apache-2.0

package server

// Coordinator tools: the cluster and its servers. One line per tool; see ai_tools.go
// for the fields and R19 for the rules.
var aiToolsCluster = []aiToolDef{
	{Name: "nodes_list", Desc: "List cluster nodes with role, state, cordon and revision.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/nodes", Props: afterQ},
	{Name: "nodes_summary", Desc: "Per-node CPU, memory and disk usage summary.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/nodes/summary", Props: tenantQ},
	{Name: "node_tasks", Desc: "Containers (tasks) running on one node.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/nodes/{node}/tasks", Props: map[string]any{"tenant": str("tenant ID to narrow to"), "after": str("page cursor")}},
	{Name: "node_storage", Desc: "Storage roots of one node and their space.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/nodes/{node}/storage", Props: afterQ},
	{Name: "node_disks", Desc: "Disks of one node (size, used, mount).", Kind: aiKindRead, Method: "GET", Path: "/api/v1/nodes/{node}/disks"},
	{Name: "node_firewall", Desc: "One node's inbound firewall: whether sfcd controls it, policy, locked and operator rules.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/nodes/{node}/firewall"},
	{Name: "cluster_firewall", Desc: "The cluster firewall every managed node applies under its own: default policy and shared rules (required ones no node can override).", Kind: aiKindRead, Method: "GET", Path: "/api/v1/firewall"},
	{Name: "root_grants", Desc: "Which tenants may run root containers on which node (an administrator's grants; each node's node.yaml must allow them too).", Kind: aiKindRead, Method: "GET", Path: "/api/v1/cluster/root-grants"},
	{Name: "cluster_dns_upstreams", Desc: "The cluster's upstream DNS list (the node's own resolver is the entry `server`) and deny entries, with the effective list.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/cluster/dns-upstreams"},
	{Name: "dns_upstream_status", Desc: "What each node's containers last saw from their upstream DNS servers: last answer and failure, failures since the last answer, latest answer time. Without tenant: every tenant and the cluster apps (cluster readers).", Kind: aiKindRead, Method: "GET", Path: "/api/v1/dns-upstreams/status",
		Props: map[string]any{"node": str("node name to narrow to"), "tenant": str("tenant ID to narrow to")}},
	{Name: "dns_upstream_failures", Desc: "Upstream DNS failure records the nodes keep (time, upstream, asking tenant and app, kind; never the queried name), newest first, with counts per kind.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/dns-upstreams/failures",
		Props: map[string]any{"node": str("node name"), "tenant": str("tenant ID"), "app": str("app name (needs tenant)"), "upstream": str("upstream address:port"), "kind": str("timeout, refused, servfail or network"), "since": str("RFC 3339 time"), "until": str("RFC 3339 time"), "after": str("page cursor (next)"), "limit": integer("at most this many (default 50, up to 100)")}},
	{Name: "tenant_dns_upstreams", Desc: "One tenant's upstream DNS additions and deny entries, what it inherits from the cluster and the effective list.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/dns-upstreams"},
	{Name: "app_dns_upstreams", Desc: "The upstream DNS list one app uses: its x-sfc.dns, what it inherits and what denies removed.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/apps/{app}/dns-upstreams"},
	{Name: "cluster_registries_list", Desc: "The cluster built-in image registries (system administrator): status, node, endpoint, limits. Tenants see them first on registries_list (cluster true, disabled when turned off).", Kind: aiKindRead, Method: "GET", Path: "/api/v1/cluster/registries"},
	{Name: "cluster_egress", Desc: "The cluster's outbound connection allow and deny entries for apps, with the effective allow list.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/cluster/egress"},
	{Name: "tenant_egress", Desc: "One tenant's outbound connection allow and deny entries, what it inherits from the cluster and the effective allow list.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/egress"},
	{Name: "cluster_app_egress", Desc: "A cluster app's (web) outbound connection list: its own addresses and domains, the cluster denies that apply, and automatic when it has none (every public address open).", Kind: aiKindRead, Method: "GET", Path: "/api/v1/cluster-apps/{app}/egress"},
	{Name: "app_egress", Desc: "The outbound connection list one app uses: its x-sfc.egress, what it inherits and what denies removed.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/t/{t}/apps/{app}/egress"},
	{Name: "node_firewall_log", Desc: "Earlier firewall changes of one node, newest first.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/nodes/{node}/firewall/log", Props: map[string]any{"before": str("only changes before this revision")}},
	{Name: "node_image_prune_plan", Desc: "Plan which unused images on a node can be removed and the space freed. Its plan value goes to node_image_prune.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/nodes/{node}/image-prune-plan"},
	{Name: "node_drain_plan", Desc: "Plan moving every task off a node: what moves where and what is blocked. Draining is high impact: a person does it on the node screen, never through a proposal.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/nodes/{node}/drain-plan"},
	{Name: "node_remove_plan", Desc: "What removing a node from the cluster would need and block.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/nodes/{node}/remove-plan"},
	{Name: "cluster_raft", Desc: "Control plane (Raft) status: leader, voters, health.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/raft"},
	{Name: "cluster_mesh", Desc: "Node-to-node network (mesh) links and their state.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/mesh"},
	{Name: "events_list", Desc: "Recent cluster events, newest first.", Kind: aiKindRead, Method: "GET", Path: "/api/v1/events",
		Props: map[string]any{"tenant": str("tenant ID to narrow to"), "since": str("event cursor to read after"), "limit": integer("at most this many (default 50)")}},
	{Name: "node_cordon", Desc: "Stop new placements on a node (running tasks stay).", Kind: aiKindChange, Method: "POST", Path: "/api/v1/nodes/{node}/cordon",
		Props: map[string]any{"reason": str("why, shown with the operation")}, Title: "{node} 노드에 새 배치 막기", Action: "cordon-node", Target: "node/{node}"},
	{Name: "node_uncordon", Desc: "Allow new placements on a cordoned node again.", Kind: aiKindChange, Method: "POST", Path: "/api/v1/nodes/{node}/uncordon",
		Title: "{node} 노드에 배치 다시 허용", Action: "uncordon-node", Target: "node/{node}"},
	{Name: "node_image_prune", Desc: "Remove a node's unused images (from node_image_prune_plan).", Kind: aiKindChange, Method: "POST", Path: "/api/v1/nodes/{node}/image-prune",
		Props: map[string]any{"plan": str("plan value from node_image_prune_plan")}, Required: []string{"plan"},
		Title: "{node} 노드의 쓰지 않는 이미지 정리", Action: "prune-node-images", Target: "node/{node}"},
}
