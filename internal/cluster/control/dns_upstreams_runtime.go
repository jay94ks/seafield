// SPDX-License-Identifier: Apache-2.0

package control

import (
	"net/netip"
	"strings"
	"sync"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/netpolicy"
	"github.com/jay94ks/seafield/internal/network/services"
)

// networkOwnUpstreams is a managed network's own upstream list when it
// chose one (services.UpstreamsOwn); ok is false while it follows the
// tenant or has no managed DNS policy.
func (p Policy) networkOwnUpstreams(s state.State, tenant, network string) (netpolicy.LevelRecord, bool, error) {
	key := services.ManagedDNSKey(tenant, network)
	object := s.Object(key)
	if key == "" || !object.Present {
		return netpolicy.LevelRecord{}, false, nil
	}
	var source ManagedDNSSource
	if canonical([]byte(object.Value), &source) != nil || source.Schema != 1 || source.Cluster != p.Cluster {
		return netpolicy.LevelRecord{}, false, ErrCatalog
	}
	if source.Definition.Policy.UpstreamMode != services.UpstreamsOwn {
		return netpolicy.LevelRecord{}, false, nil
	}
	rec, err := services.OwnUpstreamsRecord(source.Definition.Policy.Upstreams)
	if err != nil {
		return netpolicy.LevelRecord{}, false, ErrCatalog
	}
	return rec, true, nil
}

// DNSUpstreamLookup is the per-app upstream list a DNS service forwards
// to; managed is the managed DNS source key (services.ManagedDNSKey of the
// tenant and logical network), "" for an app-declared service. Lists come
// from the committed snapshot s, with "server"
// expanded to host (this server's resolvers). A managed network joins the
// cluster, tenant, network and asking app levels; an app-declared DNS
// service keeps its declared list less every deny of the cluster and its
// tenant. Lists are computed on first use per app and kept for this
// snapshot only. A level that cannot be read forwards nowhere.
func (p Policy) DNSUpstreamLookup(s state.State, config services.DNSConfig, managed string, host []netip.AddrPort) services.DNSUpstreamLookup {
	network, ok := strings.CutPrefix(managed, services.ManagedDNSPrefix+config.Tenant+"/")
	if managed != "" && (!ok || services.ManagedDNSKey(config.Tenant, network) != managed) {
		return func(string, string, string) []netip.AddrPort { return nil }
	}
	if managed == "" {
		var list []netip.AddrPort
		layers, err := p.dnsLayers(s, netpolicy.Scope{Tenant: config.Tenant})
		if err == nil {
			denies := netpolicy.Denies(layers...)
			for _, u := range config.Upstreams {
				if _, denied := denies.Match(u); !denied {
					list = append(list, u)
				}
			}
		}
		return func(string, string, string) []netip.AddrPort { return list }
	}
	var mu sync.Mutex
	memo := map[[3]string][]netip.AddrPort{}
	var apps *Apps
	return func(tenant, app, service string) []netip.AddrPort {
		// Another tenant's task on this network still asks with the
		// network owner's levels; its own app level never applies here.
		if tenant != config.Tenant {
			tenant, app, service = "", "", ""
		}
		key := [3]string{tenant, app, service}
		mu.Lock()
		defer mu.Unlock()
		if list, ok := memo[key]; ok {
			return list
		}
		var list []netip.AddrPort
		layers, err := p.dnsLayers(s, netpolicy.Scope{Tenant: config.Tenant, Network: network, App: app})
		if err == nil && app != "" && service != "" {
			if apps == nil {
				a, aerr := p.readOnlyApps(s)
				if aerr != nil {
					a = Apps{}
				}
				apps = &a
			}
			// A service's compose dns: adds after its app's list.
			if rec := serviceDNSUpstreams(*apps, tenant, app, service); len(rec.Allow) != 0 {
				layers = append(layers, netpolicy.Layer{From: netpolicy.Origin{Level: netpolicy.App, Tenant: tenant, App: app}, Record: rec})
			}
		}
		if err == nil {
			list = DNSUpstreamsEffective{netpolicy.Combine(netpolicy.Ordered, layers...)}.Resolve(host)
		}
		if len(memo) < 1024 {
			memo[key] = list
		}
		return list
	}
}
