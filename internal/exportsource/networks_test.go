// SPDX-License-Identifier: Apache-2.0

package exportsource

import (
	"encoding/json"
	"net/netip"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/tenancy"
)

func member(tenant, logical, node string, rev uint64, prefix string) tenancy.Network {
	return tenancy.Network{
		Tenant: tenant, ID: logical + "-" + node, Node: node, Owner: [32]byte{1, 2, 3}, Generation: 3, Revision: rev, Logical: logical,
		TunnelAddresses: []netip.Prefix{netip.MustParsePrefix("10.255.0.7/32")},
		Pools:           []tenancy.Subnet{{ID: "p", Prefix: netip.MustParsePrefix(prefix), Gateway: netip.MustParseAddr("10.1.0.1"), MTU: 1400}},
	}
}

func TestNetworksGroupMembersIntoOneRecordWithoutOwnersOrAddresses(t *testing.T) {
	recs, err := Networks([]tenancy.Network{
		member("shop", "backend", "jay2", 9, "10.1.1.0/24"),
		member("shop", "backend", "jay1", 7, "10.1.0.0/24"),
		member("blog", "web", "jay1", 3, "10.2.0.0/24"),
		{System: true, ID: "sfc-system-jay1", Node: "jay1", Logical: tenancy.SystemNetwork},
	})
	if err != nil || len(recs) != 2 {
		t.Fatal(err, len(recs))
	}
	if recs[0].OldID != "blog/web" || recs[1].OldID != "shop/backend" || recs[1].OldRevision != 9 {
		t.Fatalf("ids or revisions: %+v", recs)
	}
	var d NetworkData
	if err := json.Unmarshal(recs[1].Data, &d); err != nil {
		t.Fatal(err)
	}
	if d.Tenant != "shop" || d.Name != "backend" || len(d.Members) != 2 || d.Members[0].Node != "jay1" || d.Members[1].Node != "jay2" {
		t.Fatalf("members not grouped and ordered: %+v", d)
	}
	raw := string(recs[1].Data)
	for _, banned := range []string{"Owner", "TunnelAddresses", "Addresses", "10.255.0.7", "Revision", "Generation"} {
		if strings.Contains(raw, banned) {
			t.Fatalf("the record carries %q: %s", banned, raw)
		}
	}
}

func TestNetworksRefuseWhatHasNoFormInTheNewCluster(t *testing.T) {
	if _, err := Networks([]tenancy.Network{{Tenant: "shop", ID: "legacy", Node: "jay1"}}); err == nil {
		t.Fatal("a non-TUN network was left out silently")
	}
	a, b := member("shop", "backend", "jay1", 1, "10.1.0.0/24"), member("shop", "backend", "jay2", 1, "10.1.1.0/24")
	b.GatewayMode = "managed"
	if _, err := Networks([]tenancy.Network{a, b}); err == nil {
		t.Fatal("members that disagree were merged")
	}
}

func TestNetworksRefuseMembersThatDisagreeOnThePacketQueue(t *testing.T) {
	a := tenancy.Network{Tenant: "t", Logical: "n", Node: "a", PacketQueue: &tenancy.PacketQueue{Packets: 8, Bytes: 1024}}
	b := a
	b.Node = "b"
	b.PacketQueue = &tenancy.PacketQueue{Packets: 16, Bytes: 1024}
	if _, err := Networks([]tenancy.Network{a, b}); err == nil || !strings.Contains(err.Error(), "packet queue") {
		t.Fatalf("err = %v; members with different packet queues must be refused", err)
	}
	b.PacketQueue = nil
	if _, err := Networks([]tenancy.Network{a, b}); err == nil {
		t.Fatal("a member without a queue was merged with one that has it")
	}
}
