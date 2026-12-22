// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"net/netip"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/ingress/l4route"
)

func TestL4LimitNodeReplacesUnsetAndCapsSet(t *testing.T) {
	for _, c := range []struct{ seat, node, want int }{
		{0, 0, 0},       // nothing set: the engine's default applies
		{0, 500, 500},   // the node value replaces the default
		{2000, 0, 2000}, // no node value: the seat's own
		{2000, 500, 500},
		{100, 500, 100}, // a seat below the node's cap keeps its own
	} {
		if got := l4Limit(c.seat, c.node); got != c.want {
			t.Errorf("seat %d node %d = %d, want %d", c.seat, c.node, got, c.want)
		}
	}
}

func TestL4LimitsOfTheNodeAreRangeChecked(t *testing.T) {
	for _, c := range []struct {
		l    Limits
		want string
	}{
		{Limits{L4Connections: -1}, "l4Connections"},
		{Limits{L4Connections: maxL4Connections + 1}, "l4Connections"},
		{Limits{L4PerClient: maxL4PerClient + 1}, "l4PerClient"},
		{Limits{UDPFlows: -5}, "udpFlows"},
		{Limits{UDPPPS: maxUDPPPS + 1}, "udpPPS"},
	} {
		if err := c.l.Validate(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v, want a refusal naming %s", c.l, err, c.want)
		}
	}
	if err := (Limits{L4Connections: 1024, L4PerClient: 64, UDPFlows: 4096, UDPPPS: 2000}).Validate(); err != nil {
		t.Fatal(err)
	}
}

// The seats are built with the node's values: unset takes the node's, set is
// capped by it, and a node with no L4 values changes nothing.
func TestSeatSpecsFollowTheNodesL4Limits(t *testing.T) {
	m := &Manager{}
	bind := netip.MustParseAddrPort("127.0.0.1:1")
	tcpOwn := l4Seat{proto: "tcp", config: l4route.TCPConfig{Limits: &l4route.TCPLimits{Connections: 5000, PerClient: 10}}}
	tcpNone := l4Seat{proto: "tcp"}
	udpOwn := l4Seat{proto: "udp", udp: l4route.UDPConfig{Limits: &l4route.UDPLimits{Flows: 100000, PPS: 10}}}
	udpNone := l4Seat{proto: "udp"}

	if s, _ := m.l4Spec(nil, tcpNone, bind); s.Connections != 0 || s.PerClient != 0 {
		t.Fatalf("no node values must leave the engine defaults: %+v", s)
	}
	if err := m.SetLimits(Limits{L4Connections: 300, L4PerClient: 20, UDPFlows: 1000, UDPPPS: 50}); err != nil {
		t.Fatal(err)
	}
	if s, _ := m.l4Spec(nil, tcpNone, bind); s.Connections != 300 || s.PerClient != 20 {
		t.Fatalf("an unset seat takes the node's: %+v", s)
	}
	if s, _ := m.l4Spec(nil, tcpOwn, bind); s.Connections != 300 || s.PerClient != 10 {
		t.Fatalf("a seat is capped by the node and keeps a smaller own value: %+v", s)
	}
	if s, _ := m.l4UDPSpec(nil, udpNone, bind); s.Flows != 1000 || s.PPS != 50 {
		t.Fatalf("an unset udp seat takes the node's: %+v", s)
	}
	if s, _ := m.l4UDPSpec(nil, udpOwn, bind); s.Flows != 1000 || s.PPS != 10 {
		t.Fatalf("a udp seat is capped by the node: %+v", s)
	}
}
