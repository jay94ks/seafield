// SPDX-License-Identifier: Apache-2.0

package control

import (
	"net/netip"
	"testing"

	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/tenancy"
)

func vpnTestSeat(node string, port uint16, app string) tree.Point {
	addr := tree.Address{Node: node, Proto: tree.ProtoUDP, Ports: []uint16{port}}
	return tree.Point{ID: "seat-" + node, Kind: tree.PointUDP, Address: addr, Owner: tree.Owner{Tenant: "t"},
		Routable: &tree.RoutableRef{Kind: "ingress/vpn:v1", Resolved: "ingress/vpn:v1", Config: []byte(`{"App":"` + app + `"}`)}}
}

// An entrance is told by the seat's UDP
// port and the address the node ANNOUNCES; the seat's own bind address is not
// what a client reaches (a node behind NAT binds a private address).
func TestVPNConfigViewUsesTheAnnouncedAddress(t *testing.T) {
	app := VirtualApp{Tenant: "t", App: "vpn", Network: "net", Pool: "10.8.0.0/24", Gateways: []string{"a", "b", "c", "d"}}
	tr := tree.Tree{Points: map[string]tree.Point{
		"a": vpnTestSeat("a", 51820, "vpn"),
		"b": vpnTestSeat("b", 51821, "vpn"),
		"c": vpnTestSeat("c", 51822, "vpn"),
		// the seat of another app of the tenant is not this app's seat
		"d": vpnTestSeat("d", 51823, "other"),
	}}
	gw := func(node string, on bool, addrs ...string) NodeGatewaysRecord {
		var l []netip.Addr
		for _, a := range addrs {
			l = append(l, netip.MustParseAddr(a))
		}
		return NodeGatewaysRecord{Node: node, Configuration: ingress.GatewayConfiguration{
			External: ingress.Gateway{Enabled: on, Addresses: l},
			// the bind side differs from what is announced
			Local: ingress.Gateway{Enabled: true, Addresses: []netip.Addr{netip.MustParseAddr("192.168.0.9")}}}}
	}
	im := IngressManagement{NodeGatewaysRecords: []NodeGatewaysRecord{gw("a", true, "203.0.113.7"), gw("b", false, "203.0.113.8"), gw("c", true, "203.0.113.9"), gw("d", true, "203.0.113.10")}}
	nets := []tenancy.Network{{Tenant: "t", ID: "n1", Logical: "net", Pools: []tenancy.Subnet{{Prefix: netip.MustParsePrefix("10.20.1.5/24")}}}, {Tenant: "u", Logical: "net", Pools: []tenancy.Subnet{{Prefix: netip.MustParsePrefix("10.99.0.0/24")}}}}

	v := vpnConfigFrom(app, tr, im, nets)
	if len(v.Routes) != 2 || v.Routes[0] != "10.20.1.0/24" || v.Routes[1] != "10.8.0.0/24" {
		t.Fatal(v.Routes)
	}
	by := map[string]VPNEntranceView{}
	for _, e := range v.Entrances {
		by[e.Node] = e
	}
	a := by["a"]
	if len(a.Reasons) != 0 || a.Port != 51820 || len(a.Addresses) != 1 || a.Addresses[0] != "203.0.113.7" {
		t.Fatalf("a: %+v", a)
	}
	if b := by["b"]; len(b.Reasons) != 1 || b.Reasons[0] != VPNReasonNoAddress {
		t.Fatalf("b (external gateway off): %+v", b)
	}
	// c has a seat and an announced address; its key is asked live by the caller.
	if c := by["c"]; len(c.Reasons) != 0 || c.Port != 51822 || c.Addresses[0] != "203.0.113.9" {
		t.Fatalf("c: %+v", c)
	}
	if d := by["d"]; len(d.Reasons) != 1 || d.Reasons[0] != VPNReasonNoSeat {
		t.Fatalf("d (seat of another app): %+v", d)
	}
}
