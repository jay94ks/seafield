// SPDX-License-Identifier: Apache-2.0

package network

import (
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestPickBuildPool(t *testing.T) {
	first, err := PickBuildPool([32]byte{}, nil)
	if err != nil || first != netip.MustParsePrefix("198.18.0.0/29") {
		t.Fatal(first, err)
	}
	next, err := PickBuildPool([32]byte{}, []TakenPrefix{{first, "a running build"}})
	if err != nil || next != netip.MustParsePrefix("198.18.0.8/29") {
		t.Fatal(next, err)
	}
	// The last /29 wraps to the first.
	last, err := PickBuildPool([32]byte{0xff, 0xff, 0xff, 0xff}, []TakenPrefix{{netip.MustParsePrefix("198.18.255.248/29"), "x"}})
	if err != nil || last != first {
		t.Fatal(last, err)
	}
	_, err = PickBuildPool([32]byte{}, []TakenPrefix{{netip.MustParsePrefix("198.18.0.0/15"), "the host route on eth0"}})
	if err == nil || !strings.Contains(err.Error(), "198.18.0.0/15 is held by the host route on eth0") {
		t.Fatal(err)
	}
}

// A build's source address has to pass what every egress source passes, or
// its lists could not be written.
func TestBuildBridgeIsAnOrdinaryManagedSource(t *testing.T) {
	p := netip.MustParsePrefix("198.18.0.8/29")
	s, err := BuildBridge("o", [32]byte{1}, p, 1450)
	if err != nil {
		t.Fatal(err)
	}
	if s.GatewayMode != ManagedGatewayMode || s.Pools[0].Gateway != netip.MustParseAddr("198.18.0.9") {
		t.Fatal(s.GatewayMode, s.Pools[0].Gateway)
	}
	source := netip.MustParseAddr("198.18.0.10")
	if !packetAddress(source) {
		t.Fatal("not a packet address")
	}
	if _, err := normalizeEgress([]EgressSource{{Source: source, Allow: []netip.Prefix{netip.MustParsePrefix("0.0.0.0/0")}}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := BuildBridge("o", [32]byte{1}, netip.MustParsePrefix("10.0.0.0/29"), 1450); err == nil {
		t.Fatal("a prefix outside the build range was accepted")
	}
}
