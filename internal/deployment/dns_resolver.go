// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"encoding/json"

	"github.com/jay94ks/seafield/internal/network/services"
	"github.com/jay94ks/seafield/internal/workload"
	"net/netip"
	"slices"
)

func (s ComposeService) resolverSpec() (*workload.Resolver, error) {
	if s.DNS == nil && s.DNSSearch == nil {
		return nil, nil
	}
	r := &workload.Resolver{Search: slices.Clone(s.DNSSearch)}
	for _, ip := range s.DNS {
		a, err := netip.ParseAddr(ip)
		if err != nil {
			return nil, ErrInputs
		}
		r.Servers = append(r.Servers, a)
	}
	if r.Validate() != nil {
		return nil, ErrInputs
	}
	return r, nil
}

// Every app task on a managed network asks that network's DNS: sfcd sets the
// node-local gateway and the app-qualified search zone from the current
// managed policy (a service's dns: are its upstream additions, not its
// resolver; Jay 2026-11-29 02:36 KST). Replicas share the managed DNS registration of their logical
// service and must have it; the first instance uses it when it is there.
func resolveReplicaDNS(b Blueprint, ctx PlanningContext, instance TaskInstance, service ComposeService, networks map[string]ComposeNetwork, borrowed map[string]NetworkReference) (ComposeService, error) {
	strict := instance.Ordinal != 0
	if !strict && !b.sfcResolver() {
		return service, nil
	}
	var servers, search []string
	for _, alias := range mapKeys(service.Networks) {
		definition := networks[alias]
		if !definition.External {
			if strict && (definition.Sfc.DNS == nil || !definition.Sfc.DNS.Enabled) {
				return service, inputError("REPLICA_DNS_REQUIRED", alias)
			}
			continue
		}
		reference, ok := borrowed[ResourceKey("network-ref", b.d.Tenant, b.d.App, alias+"/"+instance.Node)]
		key := services.ManagedDNSKey(b.d.Tenant, reference.ManagedName)
		object := ctx.Current[key]
		var source services.ManagedDNSSource
		if !ok || !ctx.Features["managed-dns"] || !object.Present || object.Generation == 0 || object.Revision < object.Generation || json.Unmarshal([]byte(object.Value), &source) != nil || source.Schema != 1 || source.Cluster != b.d.Cluster || !identifier(source.Principal) || source.Definition.Schema != 1 || services.ManagedDNSKey(source.Definition.Tenant, source.Definition.Network) != key || !source.Definition.Policy.Enabled {
			if !strict {
				continue
			}
			return service, inputError("REPLICA_DNS_REQUIRED", alias)
		}
		zone, err := services.Domain(source.Definition.Policy.Zone)
		if err != nil {
			return service, err
		}
		for _, pool := range reference.Pools {
			if !slices.Contains(servers, pool.Gateway.String()) {
				servers = append(servers, pool.Gateway.String())
			}
		}
		for _, domain := range []string{b.d.App + "." + zone, zone} {
			if !slices.Contains(search, domain) {
				search = append(search, domain)
			}
		}
	}
	if !strict && service.DNS == nil && service.DNSSearch == nil {
		if previous, ok := previousTaskResolver(b, ctx, instance); ok && stillServed(previous.DNS, servers) {
			// An existing first instance keeps the resolver it was created
			// with while its servers remain, so attaching another network
			// still updates the task in place.
			service.DNS, service.DNSSearch = previous.DNS, previous.DNSSearch
			_, err := service.resolverSpec()
			return service, err
		}
	}
	if service.DNS == nil && len(servers) != 0 {
		service.DNS = servers
	}
	if service.DNSSearch == nil && len(search) != 0 {
		service.DNSSearch = search
	}
	_, err := service.resolverSpec()
	return service, err
}

// Resolve only omitted native resolver inputs from the declared managed network.
// The same helper is used for planning and source/snapshot correspondence. A
// changed zone/gateway changes the task spec; TTL/cache changes do not.
func resolveServiceDNS(service ComposeService, networks map[string]ComposeNetwork) ComposeService {
	var servers, search []string
	for _, id := range mapKeys(service.Networks) {
		network := networks[id]
		if network.External || network.Sfc.DNS == nil || !network.Sfc.DNS.Enabled {
			continue
		}
		pool, ok := network.Sfc.Pools[service.Sfc.Node]
		if !ok {
			continue
		}
		if !slices.Contains(servers, pool.Gateway) {
			servers = append(servers, pool.Gateway)
		}
		if !slices.Contains(search, network.Sfc.DNS.Zone) {
			search = append(search, network.Sfc.DNS.Zone)
		}
	}
	if service.DNS == nil {
		service.DNS = servers
	}
	if service.DNSSearch == nil {
		service.DNSSearch = search
	}
	return service
}

func previousTaskResolver(b Blueprint, ctx PlanningContext, instance TaskInstance) (ComposeService, bool) {
	object := ctx.Current[ResourceKey("task", b.d.Tenant, b.d.App, instance.ResourceID())]
	if !object.Present {
		return ComposeService{}, false
	}
	var goal GoalCommand
	var previous ComposeService
	if json.Unmarshal([]byte(object.Value), &goal) != nil || goal.Cluster != b.d.Cluster || goal.Tenant != b.d.Tenant || goal.App != b.d.App || goal.Deployment != b.d.Deployment || goal.Kind != "task" || goal.Node != instance.Node || goal.Owner != ctx.Nodes[instance.Node].Key || json.Unmarshal(goal.Config, &previous) != nil {
		return ComposeService{}, false
	}
	return previous, true
}

func stillServed(previous, servers []string) bool {
	for _, server := range previous {
		if !slices.Contains(servers, server) {
			return false
		}
	}
	return true
}
