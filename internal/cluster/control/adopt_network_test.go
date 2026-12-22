// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/json"
	"net/netip"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/exportbundle"
	"github.com/jay94ks/seafield/internal/tenancy"
)

func networkAdoption(t *testing.T, d NetworkAdoption, rev uint64) exportbundle.Adoption {
	t.Helper()
	data, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	a := exportbundle.Adoption{Kind: "networks", OldID: d.Tenant + "/" + d.Name, OldRevision: rev, BundleID: "bundle-1", Data: data}
	a.Digest = exportbundle.AdoptionDigest(a)
	return a
}

func adoptedNetworkData(name string, nodes ...string) NetworkAdoption {
	d := NetworkAdoption{Tenant: "tenant", Name: name}
	for i, n := range nodes {
		d.Members = append(d.Members, NetworkAdoptionMember{Node: n, Pools: []tenancy.Subnet{{ID: "pool", Prefix: netip.MustParsePrefix("10.81." + string(rune('0'+i)) + ".0/24"), Gateway: netip.MustParseAddr("10.81." + string(rune('0'+i)) + ".1"), MTU: 1280}}})
	}
	return d
}

// adopt-network registers a TUN network with the provenance on every member:
// the new cluster fills in the owner keys and tunnel addresses, a retry of the
// same export is "already", and each refusal names the item and the rule.
func TestAdoptNetwork(t *testing.T) {
	f, _ := newClusterNodes(t, 2)
	tunNetwork(t, f, "plain", []string{"node-a"})
	d := adoptedNetworkData("shared", "node-a", "node-b")
	a := networkAdoption(t, d, 9)
	f.apply("adopt-net", AdoptNetworkAction, 0, a, state.Applied)
	r, err := f.p.Resources(f.s)
	if err != nil {
		t.Fatal(err)
	}
	members := 0
	for _, v := range r.Networks.AllNetworks() {
		if v.Logical != "shared" {
			continue
		}
		members++
		if v.Adopted == nil || v.Adopted.ExportDigest != a.Digest || v.Adopted.OldID != "tenant/shared" || v.Adopted.OldRevision != 9 || v.Owner == ([32]byte{}) || len(v.TunnelAddresses) != 1 {
			t.Fatalf("adopted member: %+v", v)
		}
	}
	if members != 2 {
		t.Fatal("members:", members)
	}
	items, err := f.p.Adopted(f.s, "networks")
	if err != nil || len(items) != 1 || items["tenant/shared"] != (AdoptedItem{Digest: a.Digest, NewID: "tenant/shared"}) {
		t.Fatalf("adopted networks: %v %v", items, err)
	}
	f.apply("adopt-net-again", AdoptNetworkAction, 0, a, state.NotMet)
	if _, res := f.try("admin", AdoptNetworkAction, 0, a); !strings.Contains(res.Reason, "already adopted") {
		t.Fatalf("the same export again: %v %q", res.Code, res.Reason)
	}
	// Other content under the name, a tenant that is not adopted, a node that
	// has not joined, and a network created the ordinary way all refuse by name.
	other := adoptedNetworkData("shared", "node-a")
	if _, res := f.try("admin", AdoptNetworkAction, 0, networkAdoption(t, other, 9)); res.Code != state.NotMet || !strings.Contains(res.Reason, "already exists") {
		t.Fatalf("other content under the name: %v %q", res.Code, res.Reason)
	}
	ghost := adoptedNetworkData("lan", "node-a")
	ghost.Tenant = "ghost"
	if _, res := f.try("admin", AdoptNetworkAction, 0, networkAdoption(t, ghost, 1)); res.Code != state.NotMet || !strings.Contains(res.Reason, "tenant ghost") {
		t.Fatalf("a tenant not adopted: %v %q", res.Code, res.Reason)
	}
	away := adoptedNetworkData("lan", "node-z")
	if _, res := f.try("admin", AdoptNetworkAction, 0, networkAdoption(t, away, 1)); res.Code != state.NotMet || !strings.Contains(res.Reason, "node node-z") {
		t.Fatalf("a node that has not joined: %v %q", res.Code, res.Reason)
	}
	if _, res := f.try("admin", AdoptNetworkAction, 0, networkAdoption(t, adoptedNetworkData("plain", "node-a"), 1)); res.Code != state.NotMet || !strings.Contains(res.Reason, "already exists") {
		t.Fatalf("a network made the ordinary way: %v %q", res.Code, res.Reason)
	}
	// Overlapping pools belong to the new cluster's rules, not to the export.
	clash := adoptedNetworkData("clash", "node-a")
	clash.Members[0].Pools[0].Prefix = netip.MustParsePrefix("10.81.0.0/24")
	if _, res := f.try("admin", AdoptNetworkAction, 0, networkAdoption(t, clash, 1)); res.Code != state.NotMet || !strings.Contains(res.Reason, "network rules") {
		t.Fatalf("overlapping pools: %v %q", res.Code, res.Reason)
	}
	// Only the system administrator re-registers.
	f.session.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read, access.ManageNetwork}}}
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	if _, res := f.try("admin", AdoptNetworkAction, 0, networkAdoption(t, adoptedNetworkData("late", "node-a"), 1)); res.Code == state.Applied {
		t.Fatal("a network manager adopted a network")
	}
}
