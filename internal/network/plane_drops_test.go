// SPDX-License-Identifier: Apache-2.0

package network

import (
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/sfcp"
)

// The drop log names the check a packet failed; the policy lists its
// addresses for the endpoint diff log.
func TestPlaneDropReasons(t *testing.T) {
	local, remote := [32]byte{1}, [32]byte{2}
	n := [16]byte{3}
	mine, theirs, gone := netip.MustParseAddr("10.0.0.2"), netip.MustParseAddr("10.0.0.3"), netip.MustParseAddr("10.0.0.4")
	policy, err := NewPacketPolicy([]Endpoint{{Owner: local, Network: n, ID: [16]byte{1}, Address: mine}, {Owner: remote, Network: n, ID: [16]byte{2}, Address: theirs}})
	if err != nil {
		t.Fatal(err)
	}
	if got := policy.Addresses(); !slices.Equal(got, []netip.Addr{mine, theirs}) {
		t.Fatal(got)
	}
	if e, ok := policy.EndpointAt(theirs); !ok || e.Owner != remote {
		t.Fatal(e, ok)
	}
	p := &PacketPlane{local: local, network: n}
	plan := &PacketPlan{Policy: policy}
	for _, c := range []struct {
		src, dst netip.Addr
		want     string
	}{
		{mine, gone, "destination address is no endpoint"},
		{gone, theirs, "source address is no endpoint"},
		{theirs, mine, "not this server"},
		{mine, mine, "on this server"},
	} {
		if got := p.endpointReason(plan, c.src, c.dst); !strings.Contains(got, c.want) {
			t.Fatal(c.src, c.dst, got)
		}
	}
	if got := p.inboundReason(plan, nil, sfcp.Frame{Fields: []sfcp.Field{{}, {}, {Value: make([]byte, 16)}, {}}}, theirs, mine); !strings.Contains(got, "no peer for source owner") {
		t.Fatal(got)
	}
	if !p.dropLogDue() || p.dropLogDue() {
		t.Fatal("a plane logs one drop per period")
	}
}
