// SPDX-License-Identifier: Apache-2.0

package control

import (
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/tenancy"
)

// appMemory reads what an app of apps holds and held on each server.
func appMemory(apps Apps, quotas tenancy.Quotas) func(string, string) []deployment.MemoryClaim {
	return func(tenant, app string) []deployment.MemoryClaim {
		entry, ok := apps.lookup(appKey(tenant, app))
		if !ok {
			return nil
		}
		claims := entry.Inventory.MemoryClaims()
		for i := range claims {
			if r, held := quotas.Reservation(claims[i].Key); held {
				claims[i].HeldNode, claims[i].Held = r.Node, r.Need.Memory
			}
		}
		return claims
	}
}
