// SPDX-License-Identifier: Apache-2.0

package app

import (
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/registry"
	"github.com/jay94ks/seafield/internal/registryroute"
	"github.com/jay94ks/seafield/internal/tenancy"
)

// registryRoutes is where this node's ingress reaches each managed
// registry now (the registry/forward:v1 Routable's Resolver). It is rebuilt
// from each committed view, so an owner move or a stop takes effect on the
// next request without rebuilding the ingress spec.
type registryRoutes struct {
	table atomic.Pointer[map[string]registryroute.Backend]
}

func (t *registryRoutes) resolve(tenant, id string) registryroute.Backend {
	m := t.table.Load()
	if m == nil {
		return registryroute.Backend{Code: registryroute.CodeUnknown}
	}
	b, ok := (*m)[tenant+"/"+id]
	if !ok {
		return registryroute.Backend{Code: registryroute.CodeUnknown}
	}
	return b
}

// reconcileRegistryRoutes refreshes the table from v. The first call
// installs the resolver.
func (r *Runtime) reconcileRegistryRoutes(v cluster.View) error {
	if r.installation == nil {
		return nil
	}
	book, err := r.controlPolicy.Registries(v.State)
	if err != nil {
		return err
	}
	resources, err := r.controlPolicy.Resources(v.State)
	if err != nil {
		return err
	}
	self := r.installation.record.Root.Self.ID
	table := map[string]registryroute.Backend{}
	for _, entry := range book.Entries() {
		table[entry.Spec.Tenant+"/"+entry.Spec.ID] = registryRouteBackend(entry, self, resources.Networks)
	}
	if r.registry.routes.table.Swap(&table) == nil {
		registryroute.SetResolver(r.registry.routes.resolve)
	}
	return nil
}

// registryRouteBackend is entry's backend as seen from node: the serving
// run's address (loopback on the owner itself, else the owner's fixed
// server address over sfc-system), or why there is none.
func registryRouteBackend(entry control.RegistryEntry, node string, networks tenancy.Networks) registryroute.Backend {
	run := entry.Active
	if entry.Deleted && run == nil {
		return registryroute.Backend{Code: registryroute.CodeUnknown}
	}
	if run == nil || run.Ready == nil || run.StartProblem != nil || run.Draining {
		return registryroute.Backend{Code: registryroute.CodeStopped}
	}
	spec := run.Spec
	addr, port, ok := registryRouteAddress(spec, node, networks)
	if !ok {
		return registryroute.Backend{Code: registryroute.CodeUnreachable}
	}
	u, err := url.Parse("https://" + spec.Authority)
	if err != nil || u.Hostname() == "" {
		return registryroute.Backend{Code: registryroute.CodeUnknown}
	}
	return registryroute.Backend{Address: addr.String(), Port: port, ServerName: strings.ToLower(u.Hostname()), BlobBytes: spec.Blobs.BlobBytes}
}

// registryRouteAddress is where ingress on node reaches the registry's
// owner. A registry listening on one other address (a LAN IP) cannot be
// reached from another node.
func registryRouteAddress(spec registry.Specification, node string, networks tenancy.Networks) (netip.Addr, uint16, bool) {
	listen, err := netip.ParseAddrPort(spec.Address)
	if err != nil {
		return netip.Addr{}, 0, false
	}
	if spec.Node == node {
		addr := listen.Addr()
		if addr.IsUnspecified() {
			addr = netip.MustParseAddr("127.0.0.1")
			if listen.Addr().Is6() {
				addr = netip.IPv6Loopback()
			}
		}
		return addr, listen.Port(), true
	}
	server, ok := networks.NodeAddress(spec.Node)
	if !ok || !listen.Addr().IsUnspecified() && listen.Addr() != server {
		return netip.Addr{}, 0, false
	}
	return server, listen.Port(), true
}
