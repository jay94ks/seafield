// SPDX-License-Identifier: Apache-2.0

package app

import (
	"net/netip"
	"testing"

	"github.com/jay94ks/seafield/internal/network"
)

// A container added, then replaced, in network B changes the packet policy of
// a node that is only in network A (it sees B through an open bridge) and none
// of the config bytes: view.Rows of A holds B's tunnel rows, not B's tasks. The
// plane kept for an unchanged source must follow both changes, in place.
func TestAPlaneKeptForABridgedNetworkFollowsAContainerAddedAndReplacedInB(t *testing.T) {
	cluster := [32]byte{1}
	a, b := network.NetworkID(cluster, "a"), network.NetworkID(cluster, "b")
	ownerA, ownerB := [32]byte{10}, [32]byte{11}
	ep := func(net [16]byte, owner [32]byte, id byte, addr string) network.Endpoint {
		return network.Endpoint{Owner: owner, Network: net, ID: [16]byte{id}, Address: netip.MustParseAddr(addr)}
	}
	own := []network.Endpoint{ep(a, ownerA, 1, "10.241.1.1")}
	serverB := ep(b, ownerB, 2, "10.241.2.1")
	pair := []network.BridgedNetworks{{a, b}}
	policyWith := func(inB ...network.Endpoint) network.PacketPolicy {
		all := append([]network.Endpoint(nil), own...)
		all = append(all, acrossEndpoints(all, append([]network.Endpoint{serverB}, inB...))...)
		p, err := network.NewPacketPolicy(all, pair...)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	none := policyWith()
	added := policyWith(ep(b, ownerB, 3, "10.241.2.10"))
	replaced := policyWith(ep(b, ownerB, 4, "10.241.2.11"))

	config := []byte("rows of A, wires, limits, across: none of them holds a container of B")
	kept := packetPlanSource(config, none)
	if packetPlanSource(config, added) == kept {
		t.Fatal("a container added in B left the source of A's plane unchanged")
	}
	if packetPlanSource(config, replaced) == packetPlanSource(config, added) {
		t.Fatal("a container replaced in B left the source of A's plane unchanged")
	}
	if packetPlanSource(config, replaced) != packetPlanSource(config, policyWith(ep(b, ownerB, 4, "10.241.2.11"))) {
		t.Fatal("the source of equal policies differs")
	}

	// the serving plane follows both by Retarget, with the same TUN
	spec := network.TunnelSpec{Schema: 1, Owner: "owner", Network: "tenant/shop/network/a", MTU: 1280, RouteMetric: 100,
		Addresses: []netip.Prefix{netip.MustParsePrefix("10.241.1.1/32")}, Routes: []netip.Prefix{netip.MustParsePrefix("10.241.2.0/24")}}
	io := idlePacketIO{stop: make(chan struct{})}
	plane, err := network.NewPacketPlane(t.Context(), ownerA, a, spec, io, network.PacketLimits{QueuePackets: 2, QueueBytes: 4096}, network.PacketPlan{Policy: none})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		close(io.stop)
		plane.Stop()
	}()
	for name, next := range map[string]network.PacketPolicy{"added": added, "replaced": replaced} {
		if err := plane.Retarget(spec, network.PacketPlan{Policy: next}); err != nil || plane.Err() != nil {
			t.Fatalf("the plane did not follow the container %s in place: %v %v", name, err, plane.Err())
		}
	}
}
