// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"path/filepath"

	"github.com/jay94ks/seafield/internal/network"
)

// openOldNetworks sets up the takeover of the old cluster's networks: what to
// look for comes from the adoptions in the cluster, and the cutover marker
// says whether a taken-over network may be removed or replaced yet. The
// records and the marker are in the first state folder, which a key rotation
// does not move.
func (r *Runtime) openOldNetworks() (*network.OldNetworks, error) {
	stateDir := r.stateDir
	if r.parentRuntime != nil {
		stateDir = r.parentRuntime.stateDir // an earlier key's owner
	}
	return network.OpenOldNetworks(filepath.Join(stateDir, "network", "old-networks.json"),
		func(ctx context.Context, key string) (network.OldSource, bool, error) {
			view, err := r.Engine().Read(ctx, false)
			if err != nil {
				return network.OldSource{}, false, err
			}
			oldKey, owners, ok, err := r.controlPolicy.OldBridge(view.State, key)
			return network.OldSource{Key: oldKey, Owners: owners}, ok, err
		},
		func() bool { return cutoverOpen(stateDir) })
}
