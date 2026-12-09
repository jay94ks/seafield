// SPDX-License-Identifier: Apache-2.0

package diagnet

import (
	"testing"

	"github.com/vishvananda/netlink"
)

func TestConntrackFilterMatches(t *testing.T) {
	flow := &netlink.ConntrackFlow{Forward: netlink.IPTuple{SrcIP: []byte{10, 254, 0, 2}, DstIP: []byte{1, 1, 1, 1}, Protocol: 6, SrcPort: 4000, DstPort: 443}, Mark: 0x5fc0e9e5, Zone: 3}
	for f, want := range map[ConntrackFilter]bool{
		{}:                              true,
		{Src: "10.254.0.0/16"}:          true,
		{Src: "10.254.0.3"}:             false,
		{Dst: "1.1.1.1", Proto: "tcp"}:  true,
		{Proto: "udp"}:                  false,
		{Mark: "0x5fc0e9e5"}:            true,
		{Mark: "0x5fc00000/0xffff0000"}: true,
		{Mark: "0x1"}:                   false,
		{Zone: 3}:                       true,
		{Zone: 4}:                       false,
	} {
		m, err := f.matcher()
		if err != nil || m(flow) != want {
			t.Fatalf("%+v: %v (%v)", f, !want, err)
		}
	}
	if _, err := (ConntrackFilter{Src: "x"}).matcher(); err == nil {
		t.Fatal("bad address accepted")
	}
	if got := flowOf(flow); got.Src != "10.254.0.2:4000" || got.Dst != "1.1.1.1:443" || got.Proto != "tcp" || got.Mark != "0x5fc0e9e5" {
		t.Fatalf("flow = %+v", got)
	}
}

// Conntrack reads this namespace's table; it may be empty, and the module
// may be missing in a test container.
func TestConntrackReads(t *testing.T) {
	flows, total, _, err := Conntrack(ConntrackFilter{}, 0, 10)
	if err != nil {
		t.Skip("conntrack:", err)
	}
	if len(flows) > 10 || total < len(flows) {
		t.Fatalf("%d flows of %d", len(flows), total)
	}
}
