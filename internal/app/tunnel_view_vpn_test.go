// SPDX-License-Identifier: Apache-2.0

package app

import (
	"net/netip"
	"reflect"
	"slices"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/vpnforward"
)

func TestUserEndpointsGoToTheNetworkOfTheAppsTunnelAndNowhereElse(t *testing.T) {
	cluster := [32]byte{4}
	sources := map[string]control.ManagedNetworkSource{
		"a": {Network: tenancy.Network{Tenant: "t", Logical: "lan"}, Tunnel: &network.TunnelSpec{Network: "tun-lan"}},
		"b": {Network: tenancy.Network{Tenant: "t", Logical: "dmz"}, Tunnel: &network.TunnelSpec{Network: "tun-dmz"}},
		"c": {Network: tenancy.Network{Tenant: "t", Logical: "gone"}, Tunnel: &network.TunnelSpec{Network: "tun-gone"}, Closed: &tenancy.NetworkClosure{}},
	}
	books := vpnforward.Books{
		Apps: control.VirtualApps{Revision: 2, Apps: []control.VirtualApp{{Tenant: "t", App: "vpn", Network: "lan"}, {Tenant: "t", App: "old", Network: "gone"}}},
		Addresses: control.VPNAddresses{Revision: 2, Addresses: []control.VPNAddress{
			{Tenant: "t", App: "vpn", Credential: "c1", Address: "10.8.0.2", Revision: 1},
			{Tenant: "t", App: "old", Credential: "c2", Address: "10.9.0.2", Revision: 1},
		}},
	}
	got := userEndpoints(cluster, sources, books)
	if len(got) != 1 || len(got["tun-lan"]) != 1 {
		t.Fatalf("endpoints by network: %v", got)
	}
	e := got["tun-lan"][0]
	if e.Address != netip.MustParseAddr("10.8.0.2") || e.Owner != network.VirtualOwner(cluster, vpnforward.AppID("t", "vpn")) {
		t.Fatalf("endpoint %+v", e)
	}
	if !reflect.DeepEqual(got, userEndpoints(cluster, sources, books)) {
		t.Fatal("the same state gave another answer")
	}
	// a node's own endpoints and the users' make one valid policy, and the
	// users alone never name a node
	if _, err := network.NewPacketPolicy(got["tun-lan"]); err != nil {
		t.Fatal(err)
	}
}

func TestABridgeSurvivesAUserAddressThatCollidesAcrossIt(t *testing.T) {
	cluster := [32]byte{4}
	n1, n2 := network.NetworkID(cluster, "n1"), network.NetworkID(cluster, "n2")
	ep := func(owner byte, net [16]byte, id byte, addr string) network.Endpoint {
		return network.Endpoint{Owner: [32]byte{owner}, Network: net, ID: [16]byte{id}, Address: netip.MustParseAddr(addr)}
	}
	plain := []network.Endpoint{ep(1, n1, 1, "10.0.0.5")}
	user := ep(9, n1, 2, "10.8.0.2")
	other := []network.Endpoint{ep(2, n2, 3, "10.9.0.5")}
	pairs := []network.BridgedNetworks{{n1, n2}}

	// no collision: the users are in the widened policy
	p, kept, _, err := widenPolicy(append(slices.Clone(plain), user), plain, [][]network.Endpoint{other}, pairs)
	if err != nil || !kept {
		t.Fatalf("no collision: kept %v, err %v", kept, err)
	}
	if _, ok := p.EndpointAt(user.Address); !ok {
		t.Fatal("the user is not in the widened policy")
	}

	// the user's address is an endpoint of the bridged network: the bridge
	// still works, the user is left out
	clash := []network.Endpoint{ep(2, n2, 3, "10.8.0.2")}
	p, kept, _, err = widenPolicy(append(slices.Clone(plain), user), plain, [][]network.Endpoint{clash}, pairs)
	if err != nil || kept {
		t.Fatalf("collision: kept %v, err %v", kept, err)
	}
	if e, ok := p.EndpointAt(netip.MustParseAddr("10.8.0.2")); !ok || e.Owner != ([32]byte{2}) {
		t.Fatal("the bridged network's endpoint is not in the policy")
	}

	// a collision of the network's own plain endpoints is still a refusal
	if _, _, _, err = widenPolicy(plain, plain, [][]network.Endpoint{{ep(2, n2, 3, "10.0.0.5")}}, pairs); err == nil {
		t.Fatal("a collision between real endpoints was accepted")
	}
}

// The anchor candidates go to the network of the app's tunnel, like its users.
func TestAnchorCandidatesGoToTheNetworkOfTheAppsTunnel(t *testing.T) {
	cluster := [32]byte{4}
	sources := map[string]control.ManagedNetworkSource{
		"a": {Network: tenancy.Network{Tenant: "t", Logical: "lan"}, Tunnel: &network.TunnelSpec{Network: "tun-lan"}},
		"b": {Network: tenancy.Network{Tenant: "t", Logical: "dmz"}, Tunnel: &network.TunnelSpec{Network: "tun-dmz"}},
	}
	books := vpnforward.Books{Apps: control.VirtualApps{Apps: []control.VirtualApp{{Tenant: "t", App: "vpn", Network: "lan", Anchors: []string{"n1", "n2"}}}}}
	got := anchorsByNetwork(cluster, sources, books)
	if len(got) != 1 || len(got["tun-lan"]) != 1 || len(got["tun-lan"][0].Candidates) != 2 {
		t.Fatalf("anchors by network: %+v", got)
	}
	if got["tun-lan"][0].Owner != network.VirtualOwner(cluster, vpnforward.AppID("t", "vpn")) {
		t.Fatal("the app has another owner than its users")
	}
}
