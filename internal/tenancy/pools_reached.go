// SPDX-License-Identifier: Apache-2.0

package tenancy

import (
	"net/netip"
	"slices"
)

// PoolsReachedFrom are the address ranges of the logical network e (the pools
// of all its members) and of every network an open bridge links it to. Only
// the same tenant and name count: another tenant's network with the same
// logical name is another network. A bridge that is closing or closed adds
// nothing. The result is in the order the networks are held.
func (n Networks) PoolsReachedFrom(e BridgeEnd) []netip.Prefix {
	ends := []BridgeEnd{e}
	for _, b := range n.BridgesOf(e) {
		if b.Phase != BridgeOpen {
			continue
		}
		other := b.A
		if other == e {
			other = b.B
		}
		if !slices.Contains(ends, other) {
			ends = append(ends, other)
		}
	}
	var out []netip.Prefix
	for _, v := range n.AllNetworks() {
		if !slices.Contains(ends, BridgeEnd{Tenant: v.Tenant, Network: v.Logical}) {
			continue
		}
		for _, pool := range v.Pools {
			if !slices.Contains(out, pool.Prefix) {
				out = append(out, pool.Prefix)
			}
		}
	}
	return out
}
