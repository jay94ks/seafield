// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"slices"
)

// takenSystemPools names the bridge devices of this node, not made by this
// sfcd, whose addresses overlap a /24 this node's system network member has or
// can be given. It only reads, and needs no engine. A state, link list or
// journal that cannot be read is an error, never "free".
func (r *Runtime) takenSystemPools(ctx context.Context) ([]string, error) {
	view, err := r.physicalOwners()[0].currentView(ctx)
	if err != nil || view.Local {
		return nil, errors.New("this node has no current committed view")
	}
	resources, err := r.controlPolicy.Resources(view.State)
	if err != nil {
		return nil, fmt.Errorf("the networks record is unreadable: %w", err)
	}
	if r.installation == nil {
		return nil, errors.New("this node is not installed")
	}
	pools := resources.Networks.SystemPoolsAhead(r.installation.record.Root.Self.ID)
	// Standby has no network manager, so it has made no bridge.
	own := map[string]bool{}
	for _, o := range r.physicalOwners() {
		if o.network == nil {
			continue
		}
		names, err := o.network.OwnBridgeDevices()
		if err != nil {
			return nil, fmt.Errorf("this node's own bridges cannot be read: %w", err)
		}
		maps.Copy(own, names)
	}
	bridges, err := hostBridges()
	if err != nil {
		return nil, fmt.Errorf("the bridge devices cannot be read: %w", err)
	}
	return takenPools(pools, bridges, own), nil
}

// takenPools lists, sorted, each pool that an address of a bridge outside own
// overlaps.
func takenPools(pools []netip.Prefix, bridges map[string][]netip.Prefix, own map[string]bool) []string {
	var taken []string
	for name, addresses := range bridges {
		if own[name] {
			continue
		}
		for _, a := range addresses {
			if i := slices.IndexFunc(pools, a.Overlaps); i >= 0 {
				taken = append(taken, fmt.Sprintf("%s (bridge %s, %s)", pools[i], name, a))
			}
		}
	}
	slices.Sort(taken)
	return taken
}
