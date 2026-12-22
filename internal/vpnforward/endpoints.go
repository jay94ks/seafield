// SPDX-License-Identifier: Apache-2.0

package vpnforward

import (
	"encoding/hex"
	"net/netip"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/network"
)

// Books are the committed books the user endpoints come from. The zero value
// has none.
type Books struct {
	Apps      control.VirtualApps
	Addresses control.VPNAddresses
}

// Endpoints returns the packet endpoints of every reserved user address of the
// virtual apps, owned by each app's virtual owner (network.VirtualOwner).
// Every policy that must know the users is built from this one function, so
// they cannot disagree. networkOf names the packet network of a tenant's
// logical network (false when that network has no tunnel here); an app whose
// network is not known yields nothing. The result is ordered by tenant, app
// and address, so equal books give an equal policy.
func Endpoints(cluster [32]byte, b Books, networkOf func(tenant, logical string) (string, bool)) []network.Endpoint {
	var out []network.Endpoint
	for _, a := range b.Apps.Apps {
		name, ok := networkOf(a.Tenant, a.Network)
		if !ok {
			continue
		}
		app := AppID(a.Tenant, a.App)
		owner := network.VirtualOwner(cluster, app)
		id := network.NetworkID(cluster, name)
		ownerText := hex.EncodeToString(owner[:])
		for _, x := range b.Addresses.Addresses {
			if x.Tenant != a.Tenant || x.App != a.App {
				continue
			}
			addr, ok := userAddr(x.Address)
			if !ok {
				continue
			}
			out = append(out, network.Endpoint{Owner: owner, Network: id, ID: network.EndpointID(cluster, name, ownerText, "vpn/"+x.Tenant+"/"+x.App+"/"+x.Credential, x.Revision, addr), Address: addr})
		}
	}
	return out
}

func userAddr(s string) (netip.Addr, bool) {
	if a, err := netip.ParseAddr(s); err == nil {
		return a.Unmap(), true
	}
	if p, err := netip.ParsePrefix(s); err == nil {
		return p.Addr().Unmap(), true
	}
	return netip.Addr{}, false
}
