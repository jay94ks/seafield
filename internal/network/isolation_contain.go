// SPDX-License-Identifier: Apache-2.0

package network

import (
	"errors"
	"fmt"
	"slices"
)

// IsolationFault is one tenant whose own entries the isolation could not
// take (ContainIsolation): that tenant is kept closed, the others go on.
type IsolationFault struct {
	Tenant string
	Err    error
}

func (f IsolationFault) Error() string {
	return fmt.Sprintf("tenant %s isolation kept closed: %v", f.Tenant, f.Err)
}
func (f IsolationFault) Unwrap() error { return f.Err }

// ContainIsolation normalizes s, keeping one tenant's error to that tenant
// (lab B5 2026-12-07: one tenant's bridge route stopped jay4's whole
// isolation, sfc-system with it). The first base prefixes of s are the
// committed pools of every network: they are not any one tenant's fault,
// and every other tenant's Bridge drops them, so a tenant left out still
// stays shut off from the others. An error in them still fails the whole.
//
// A tenant whose entries fail stays closed. Its Bridges keep their drop
// rules (leaving them out would open the Bridge, since the chains accept by
// default); of its exceptions (TUN allowances, route and across exceptions)
// it keeps only those the previous applied spec had, and if even those fail,
// none. The tenants go in sorted order, Bridges, TUNs and prefixes first and
// the exceptions after them, since an across exception may name another
// tenant's TUN. The result depends only on s, base and previous.
func ContainIsolation(s IsolationSpec, base int, previous *IsolationSpec) (IsolationSpec, []IsolationFault, error) {
	normalized, err := NormalizeIsolation(s)
	if err == nil {
		return normalized, nil, nil
	}
	if base < 0 || base > len(s.Prefixes) {
		return s, nil, err
	}
	acc := IsolationSpec{Schema: s.Schema, Owner: s.Owner, Prefixes: slices.Clone(s.Prefixes[:base])}
	if _, baseErr := NormalizeIsolation(acc); baseErr != nil {
		return s, nil, err
	}
	current := splitIsolation(IsolationSpec{Prefixes: s.Prefixes[base:], Bridges: s.Bridges, Tunnels: s.Tunnels, Routes: s.Routes, Across: s.Across})
	before := map[string]isolationPart{}
	if previous != nil {
		before = splitIsolation(*previous)
	}
	tenants := make([]string, 0, len(current))
	for tenant := range current {
		tenants = append(tenants, tenant)
	}
	slices.Sort(tenants)
	failed := map[string]error{}
	try := func(add isolationPart) bool {
		next := add.onto(acc)
		if _, err := NormalizeIsolation(next); err != nil {
			return false
		}
		acc = next
		return true
	}
	for _, tenant := range tenants {
		own := current[tenant]
		if try(own.structure()) {
			continue
		}
		_, cause := NormalizeIsolation(own.structure().onto(acc))
		failed[tenant] = cause
		closed := own.closed()
		if old, ok := before[tenant]; ok && try(closed.with(old.tunnels(), old.Prefixes)) {
			continue
		}
		if !try(closed) {
			return s, faultList(tenants, failed), errors.Join(err, fmt.Errorf("tenant %s cannot even be kept closed: %w", tenant, cause))
		}
	}
	for _, tenant := range tenants {
		own := current[tenant]
		if _, structural := failed[tenant]; !structural && try(own.exceptions()) {
			continue
		}
		if _, structural := failed[tenant]; !structural {
			_, failed[tenant] = NormalizeIsolation(own.exceptions().onto(acc))
		}
		if old, ok := before[tenant]; ok {
			kept := old.exceptions()
			kept.Across = stillOpenAcross(old.Across, own.Across)
			try(kept)
		}
	}
	normalized, err = NormalizeIsolation(acc)
	return normalized, faultList(tenants, failed), err
}

func faultList(tenants []string, failed map[string]error) []IsolationFault {
	var out []IsolationFault
	for _, tenant := range tenants {
		if err, ok := failed[tenant]; ok {
			out = append(out, IsolationFault{Tenant: tenant, Err: err})
		}
	}
	return out
}

// isolationPart is one tenant's entries of a spec. A route or across
// exception is the tenant of the Bridge it is on.
type isolationPart struct {
	Prefixes []TenantPrefix
	Bridges  []IsolationBridge
	Tunnels  []IsolationTunnel
	Routes   []IsolationRoute
	Across   []IsolationAcross
}

func splitIsolation(s IsolationSpec) map[string]isolationPart {
	out := map[string]isolationPart{}
	bridgeTenant := map[string]string{}
	for _, b := range s.Bridges {
		bridgeTenant[b.Device] = b.Tenant
		p := out[b.Tenant]
		p.Bridges = append(p.Bridges, b)
		out[b.Tenant] = p
	}
	for _, prefix := range s.Prefixes {
		p := out[prefix.Tenant]
		p.Prefixes = append(p.Prefixes, prefix)
		out[prefix.Tenant] = p
	}
	for _, t := range s.Tunnels {
		p := out[t.Tenant]
		p.Tunnels = append(p.Tunnels, t)
		out[t.Tenant] = p
	}
	for _, r := range s.Routes {
		tenant := bridgeTenant[r.Policy.Bridge]
		p := out[tenant]
		p.Routes = append(p.Routes, r)
		out[tenant] = p
	}
	for _, a := range s.Across {
		tenant := bridgeTenant[a.Bridge]
		p := out[tenant]
		p.Across = append(p.Across, a)
		out[tenant] = p
	}
	return out
}

func (p isolationPart) structure() isolationPart {
	return isolationPart{Prefixes: p.Prefixes, Bridges: p.Bridges, Tunnels: p.Tunnels}
}

func (p isolationPart) exceptions() isolationPart {
	return isolationPart{Routes: p.Routes, Across: p.Across}
}

func (p isolationPart) tunnels() []IsolationTunnel { return p.Tunnels }

// closed is the tenant's Bridges with only the prefixes they name: their
// drop rules, no allowance.
func (p isolationPart) closed() isolationPart {
	out := isolationPart{Bridges: p.Bridges}
	for _, prefix := range p.Prefixes {
		if slices.ContainsFunc(p.Bridges, func(b IsolationBridge) bool { return slices.Contains(b.Prefixes, prefix.Prefix) }) {
			out.Prefixes = append(out.Prefixes, prefix)
		}
	}
	return out
}

func (p isolationPart) with(tunnels []IsolationTunnel, prefixes []TenantPrefix) isolationPart {
	p.Tunnels = append(slices.Clone(p.Tunnels), tunnels...)
	p.Prefixes = append(slices.Clone(p.Prefixes), prefixes...)
	return p
}

func (p isolationPart) onto(s IsolationSpec) IsolationSpec {
	s.Prefixes = append(slices.Clone(s.Prefixes), p.Prefixes...)
	s.Bridges = append(slices.Clone(s.Bridges), p.Bridges...)
	s.Tunnels = append(slices.Clone(s.Tunnels), p.Tunnels...)
	s.Routes = append(slices.Clone(s.Routes), p.Routes...)
	s.Across = append(slices.Clone(s.Across), p.Across...)
	return s
}

// stillOpenAcross are the old across exceptions whose bridge (Bridge and
// Tunnel) is still in now, each no wider than both: the prefixes in both,
// a side allowed only if both allow it, and the ports only if unchanged.
func stillOpenAcross(old, now []IsolationAcross) []IsolationAcross {
	var out []IsolationAcross
	for _, o := range old {
		i := slices.IndexFunc(now, func(n IsolationAcross) bool { return n.Bridge == o.Bridge && n.Tunnel == o.Tunnel })
		if i < 0 {
			continue
		}
		n := now[i]
		if o.Protocol != n.Protocol || !slices.Equal(o.Ports, n.Ports) {
			continue
		}
		kept := IsolationAcross{Bridge: o.Bridge, Tunnel: o.Tunnel, Start: o.Start && n.Start, Accept: o.Accept && n.Accept, Protocol: o.Protocol, Ports: slices.Clone(o.Ports)}
		for _, p := range o.Prefixes {
			if slices.Contains(n.Prefixes, p) {
				kept.Prefixes = append(kept.Prefixes, p)
			}
		}
		if len(kept.Prefixes) != 0 {
			out = append(out, kept)
		}
	}
	return out
}
