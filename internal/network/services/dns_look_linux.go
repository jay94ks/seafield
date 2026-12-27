// SPDX-License-Identifier: Apache-2.0

//go:build linux

package services

import (
	"context"
	"errors"
)

// Look reports whether this node's DNS on the network now answers label, a
// cluster name such as "service.app", with an address. It asks nothing outside
// the cluster, admits no query and writes nothing. An error means the network's
// DNS cannot say now: the committed state refuses the row, or the node does not
// serve it yet.
func (o *DNSOwner) Look(ctx context.Context, tenant, id, label string) (bool, error) {
	p, err := o.policy(ctx, tenant, id)
	if err != nil {
		return false, errors.Join(ErrDNSNotServing, err)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.readyLocked(tenant, id) || o.dns.Applied(tenant, id) == 0 {
		return false, ErrDNSNotServing
	}
	protected, err := o.dns.ProtectZones(p.ProtectedZones)
	if err != nil {
		return false, err
	}
	return protected.Holds(p.Catalog, p.Networks, p.Authority, tenant, id, label, p.Unavailable)
}

// LookBridge is Look on the DNS this node binds to the bridge.
func (o *DNSOwner) LookBridge(ctx context.Context, bridge, label string) (bool, error) {
	o.mu.Lock()
	var tenant, id string
	for _, g := range o.sockets {
		if g.binding != nil && g.binding.Lease().Key == bridge {
			tenant, id = g.tenant, g.id
			break
		}
	}
	o.mu.Unlock()
	if id == "" {
		return false, ErrDNSNotServing
	}
	return o.Look(ctx, tenant, id, label)
}
