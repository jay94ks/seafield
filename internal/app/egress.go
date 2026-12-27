// SPDX-License-Identifier: Apache-2.0

package app

import (
	"net/netip"
	"slices"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/clusterapp"
	"github.com/jay94ks/seafield/internal/netpolicy"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/upstreamlog"
)

// clusterAppEgress is a cluster app container's automatic list: every
// public address, nothing private (the system network's list is never
// entered by anyone; devel/proposals/app-egress.md).
func clusterAppEgress(container netip.Addr) network.EgressSource {
	return network.EgressSource{Source: container, Allow: []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0")}, Deny: network.EgressNonPublic()}
}

// reservedIPv4 are the ranges no level opens (netpolicy Reserved).
func reservedIPv4() []netip.Prefix {
	var out []netip.Prefix
	for _, p := range netpolicy.ReservedRanges {
		if p.Addr().Is4() {
			out = append(out, p)
		}
	}
	return out
}

// subtractPrefixes is p without every hole, as few prefixes as that takes.
func subtractPrefixes(p netip.Prefix, holes []netip.Prefix) []netip.Prefix {
	overlap := false
	for _, h := range holes {
		if h.Bits() <= p.Bits() && h.Contains(p.Addr()) {
			return nil
		}
		overlap = overlap || h.Overlaps(p)
	}
	if !overlap || p.Bits() >= 32 {
		return []netip.Prefix{p}
	}
	low := netip.PrefixFrom(p.Addr(), p.Bits()+1)
	a := p.Addr().As4()
	n := uint32(a[0])<<24 | uint32(a[1])<<16 | uint32(a[2])<<8 | uint32(a[3])
	n |= 1 << (31 - p.Bits())
	high := netip.PrefixFrom(netip.AddrFrom4([4]byte{byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n)}), p.Bits()+1)
	return append(subtractPrefixes(low, holes), subtractPrefixes(high, holes)...)
}

// workspaceEgress is one workspace Task's kernel lists from its effective
// egress (cluster, workspace and app levels joined, devel/proposals/
// app-egress.md). Reserved ranges are never opened, and a private range
// only from the cluster level: a wide workspace or app range such as
// 0.0.0.0/0 opens the public part alone. A private range cannot go in the
// deny list instead, because the cluster may allow one (a NAS on the LAN).
// Domain entries are resolved by the domain cache (step 4); until then they
// open nothing. Other workspaces' ranges are dropped by the isolation table
// before the egress mark counts.
func workspaceEgress(container netip.Addr, eff netpolicy.Effective) network.EgressSource {
	reserved := reservedIPv4()
	notPublic := network.EgressNonPublic()
	src := network.EgressSource{Source: container, Deny: reserved}
	for _, e := range eff.Entries {
		if e.Entry.Kind&(netpolicy.Addr|netpolicy.Prefix) == 0 || !e.Entry.Prefix.Addr().Is4() {
			continue
		}
		holes := notPublic
		if e.From.Level == netpolicy.Cluster {
			holes = reserved
		}
		src.Allow = append(src.Allow, subtractPrefixes(e.Entry.Prefix, holes)...)
	}
	for _, d := range eff.Deny {
		if d.Entry.Kind&(netpolicy.Addr|netpolicy.Prefix) != 0 && d.Entry.Prefix.Addr().Is4() {
			src.Deny = append(src.Deny, d.Entry.Prefix)
		}
	}
	return src
}

// workspacePlan is workspaceEgress with the domain entries the cache
// resolves: each with whether the cluster level allowed it, the denies
// that apply to resolved names and addresses, and upstreams to ask.
func workspacePlan(container netip.Addr, eff netpolicy.Effective, upstreams []netip.AddrPort) egressPlan {
	p := egressPlan{source: workspaceEgress(container, eff), deny: eff.Deny}
	for _, e := range eff.Entries {
		if e.Entry.Kind == netpolicy.Domain {
			p.domains = append(p.domains, egressDomain{entry: e.Entry, cluster: e.From.Level == netpolicy.Cluster})
		}
	}
	if len(p.domains) != 0 {
		p.upstreams = upstreams
	}
	return p
}

// clusterAppPlan is cluster app name's plan: with no list of its own,
// every public address (clusterAppEgress); with one, only what it names,
// minus the cluster's denies, public addresses only, its domains asked of
// the cluster level's upstreams. A list that cannot be read opens only the
// cluster level's public upstreams (clusterAppListPlan).
func (r *Runtime) clusterAppPlan(v cluster.View, name string, container netip.Addr) egressPlan {
	eff, set, err := r.controlPolicy.ClusterAppEgress(v.State, name)
	if err == nil && !set {
		return egressPlan{source: clusterAppEgress(container)}
	}
	if err != nil {
		eff = netpolicy.Effective{}
	}
	var upstreams []netip.AddrPort
	if up, err := r.controlPolicy.EffectiveDNSUpstreams(v.State, netpolicy.Scope{}); err == nil {
		upstreams = up.Resolve(egressHostResolvers())
	}
	return clusterAppListPlan(name, container, eff, upstreams)
}

// clusterAppListPlan is the plan of a cluster app with a list of its own.
// The cluster level's public upstreams stay open too: the engine's DNS asks
// them from inside the container whenever sfcd's resolver is not in front
// (no domain on the list, or it could not listen), and a list without them
// would leave the app with no names at all.
func clusterAppListPlan(name string, container netip.Addr, eff netpolicy.Effective, upstreams []netip.AddrPort) egressPlan {
	p := workspacePlan(container, eff, upstreams)
	for _, up := range upstreams {
		if a := up.Addr().Unmap(); a.Is4() {
			p.source.Allow = append(p.source.Allow, netip.PrefixFrom(a, 32))
		}
	}
	p.source.Deny = append(p.source.Deny, network.EgressNonPublic()...)
	p.scope = upstreamlog.Source{App: name}
	return p
}

// setEgress gives this server's egress table every container address on
// it that may go out and its lists: the cluster app this server runs
// (clusterApp, invalid when none) and every workspace Task placed here.
// A Task whose lists cannot be read gets nothing (stays blocked). Domain
// entries go to the domain cache, which writes the table with what they
// resolved to.
func (r *Runtime) setEgress(v cluster.View, clusterApp netip.Addr) error {
	r.egressMu.Lock()
	defer r.egressMu.Unlock()
	r.egressClusterApp = clusterApp
	return r.writeEgress(v, clusterApp)
}

// writeEgress is setEgress under egressMu.
func (r *Runtime) writeEgress(v cluster.View, clusterApp netip.Addr) error {
	if r.egress == nil {
		return nil
	}
	var plans []egressPlan
	if clusterApp.IsValid() {
		plans = append(plans, r.clusterAppPlan(v, clusterapp.Web, clusterApp))
	}
	if r.installation != nil {
		type scoped struct {
			eff       netpolicy.Effective
			upstreams []netip.AddrPort
		}
		effective := map[netpolicy.Scope]scoped{}
		var host []netip.AddrPort
		hostRead := false
		for _, t := range r.controlPolicy.EgressTasks(v.State, r.installation.record.Root.Self.ID) {
			if t.Address == clusterApp {
				continue
			}
			scope := netpolicy.Scope{Tenant: t.Tenant, App: t.App}
			e, seen := effective[scope]
			if !seen {
				eff, err := r.controlPolicy.EffectiveEgress(v.State, scope)
				if err != nil {
					eff = netpolicy.Effective{}
				}
				e.eff = eff
				if slices.ContainsFunc(eff.Entries, func(s netpolicy.Sourced) bool { return s.Entry.Kind == netpolicy.Domain }) {
					if !hostRead {
						host, hostRead = egressHostResolvers(), true
					}
					// No upstream to ask: domains open nothing (a failure).
					if up, err := r.controlPolicy.EffectiveDNSUpstreams(v.State, scope); err == nil {
						e.upstreams = up.Resolve(host)
					}
				}
				effective[scope] = e
			}
			if p := workspacePlan(t.Address, e.eff, e.upstreams); len(p.source.Allow) != 0 || len(p.domains) != 0 {
				p.scope = upstreamlog.Source{Tenant: t.Tenant, App: t.App}
				plans = append(plans, p)
			}
		}
	}
	plans = append(plans, r.buildEgressPlans(v)...)
	if r.egressDomains != nil {
		return r.egressDomains.setPlans(plans)
	}
	sources := make([]network.EgressSource, 0, len(plans))
	for _, p := range plans {
		sources = append(sources, p.source)
	}
	return r.egress(sources)
}
