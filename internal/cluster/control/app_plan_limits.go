// SPDX-License-Identifier: Apache-2.0

package control

import (
	"fmt"
	"slices"

	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

// maxDNSGroups is how many DNS groups the network authority holds.
const maxDNSGroups = 1024

// minTunnelQueueBytes holds one smallest IPv6 packet and its queue header.
const minTunnelQueueBytes = 1280 + 120

// NodeConnectionsRefusal says why a node takes no step of a tenant for its
// connection limits, "" when it does. The owner waits on it and the plan
// refuses it.
func NodeConnectionsRefusal(q tenancy.Quotas, tenant, node string) string {
	global, gok := q.Limit("", node)
	scoped, sok := q.Limit(tenant, node)
	if gok && sok && min(global.MaxConsumers, scoped.MaxConsumers) >= 1 {
		return ""
	}
	return fmt.Sprintf("no connections allowed on %s (node limit %t, tenant limit %t, max consumers %d/%d)", node, gok, sok, global.MaxConsumers, scoped.MaxConsumers)
}

// TunnelQueueRefusal says why a node's packet queue limits take no tunnel of a
// tenant, "" when they do.
func TunnelQueueRefusal(q tenancy.Quotas, tenant, node string) string {
	global, _ := q.Limit("", node)
	scoped, _ := q.Limit(tenant, node)
	if packets := tenancy.PacketQueueLimits(global, scoped, nil); packets.QueuePackets >= 1 && packets.QueueBytes >= minTunnelQueueBytes {
		return ""
	}
	return fmt.Sprintf("packet queue too small on %s (node %d/%d, tenant %d/%d, at least 1/%d)", node, global.PacketQueuePackets, global.PacketQueueBytes, scoped.PacketQueuePackets, scoped.PacketQueueBytes, minTunnelQueueBytes)
}

// dnsGroupsRefusal says why an app that publishes names gets no DNS group, ""
// when it has one or one is left.
func dnsGroupsRefusal(apps Apps, tenant, app string) string {
	if apps.network == nil || len(apps.network.Groups) < maxDNSGroups || slices.ContainsFunc(apps.network.Groups, func(g appDNSGroup) bool {
		return g.Tenant == tenant && (g.Managed || g.App == app)
	}) {
		return ""
	}
	return fmt.Sprintf("the cluster holds %d of %d DNS groups", len(apps.network.Groups), maxDNSGroups)
}

// admitAppPlanLimits refuses a plan with a step that would only wait: its
// server or the cluster has no room for it, and nothing the app gives up in
// this deploy makes room. A case that cannot be told from here is left to the
// step itself.
func admitAppPlanLimits(plan deployment.Blueprint, requester [32]byte, resources Resources, current map[string]volumes.State, apps Apps) error {
	scope := plan.Scope()
	q := resources.Quotas
	entry, exists := apps.entries[appKey(scope.Tenant, scope.App)]
	// Consumers of the app itself, old and new: they can leave in this deploy.
	own := map[string]bool{}
	if exists {
		for _, claim := range entry.Inventory.ReadClaims() {
			own[AppConsumer(claim.Step.Key)] = true
		}
	}
	for _, step := range plan.Steps() {
		own[AppConsumer(step.Key)] = true
	}
	for _, step := range plan.Steps() {
		node := plan.StepNode(step)
		if step.Kind == "dns" {
			if reason := dnsGroupsRefusal(apps, scope.Tenant, scope.App); reason != "" {
				return &deployment.InputError{Code: "DNS_GROUPS_FULL", Path: reason}
			}
		}
		if node == "" {
			continue
		}
		if reason := NodeConnectionsRefusal(q, scope.Tenant, node); reason != "" {
			return &deployment.InputError{Code: "NODE_CONNECTIONS_NOT_ALLOWED", Path: reason}
		}
		if step.Kind == "tunnel" {
			if reason := TunnelQueueRefusal(q, scope.Tenant, node); reason != "" {
				return &deployment.InputError{Code: "TUNNEL_QUEUE_TOO_SMALL", Path: reason}
			}
		}
		if step.Kind != "task" {
			continue
		}
		id, err := deployment.ResourceIDFromKey("task", scope.Tenant, scope.App, step.Key)
		if err != nil {
			return err
		}
		needs, err := plan.InputMetadata(id, requester)
		if err != nil {
			return err
		}
		if len(needs.Sources) == 0 && len(needs.Volumes) == 0 {
			continue
		}
		global, _ := q.Limit("", node)
		scoped, _ := q.Limit(scope.Tenant, node)
		// Bindings other apps hold on the server. An app that already holds
		// one there may bind nothing new, so it is not judged.
		total, tenant, held := 0, 0, false
		for _, old := range apps.bindings.Live() {
			use := old.Needs().Use
			if use.Node != node {
				continue
			}
			held = held || use.Tenant == scope.Tenant && use.App == scope.App
			total++
			if use.Tenant == scope.Tenant {
				tenant++
			}
		}
		if !held && (total >= global.MaxConsumers || tenant >= scoped.MaxConsumers) {
			return &deployment.InputError{Code: "CONSUMER_LIMIT_REACHED", Path: fmt.Sprintf("server %s has %d of %d consumers, %d of %d for this tenant", node, total, global.MaxConsumers, tenant, scoped.MaxConsumers)}
		}
		capacity := min(global.MaxConsumers, scoped.MaxConsumers)
		for _, need := range needs.Volumes {
			volume, ok := current[need.Key]
			if !ok || slices.ContainsFunc(volume.Consumers(), func(c volumes.Consumer) bool { return c.ID == AppConsumer(step.Key) }) {
				continue
			}
			others := 0
			for _, consumer := range volume.Consumers() {
				if !own[consumer.ID] {
					others++
				}
			}
			if others >= capacity {
				return &deployment.InputError{Code: "VOLUME_CONSUMERS_FULL", Path: fmt.Sprintf("volume %s has %d consumers of other apps, server %s allows %d", need.Key, others, node, capacity)}
			}
		}
	}
	return nil
}
