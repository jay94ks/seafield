// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/binary"
	"net/netip"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload"
)

// Lab B5 (2026-12-07): node-1 is the member of two networks (core, back),
// each bridged to edge on node-0. node-0's edge TUN has a path to node-1 for
// each of them, with the scope node-1's TUN in that network computes; each
// of node-1's TUNs has its one path to node-0; core and back stay apart.
func TestServerInTwoBridgedNetworksHasAPathForEach(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	root := t.TempDir()
	admin, err := identity.Create(filepath.Join(root, "admin"))
	if err != nil {
		t.Fatal(err)
	}
	m := newManagedVoters(t, ctx, filepath.Join(root, "cluster"), admin, 2)
	resources := func() control.Resources {
		view, err := m.Nodes[0].Engine().Read(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		r, err := m.Policy.Resources(view.State)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	m.Change(0, "tenant", "create-tenant", 0, control.TenantID{ID: "shop"})
	view, _ := m.Nodes[0].Engine().Read(ctx, false)
	catalog, _ := m.Policy.Catalog(view.State)
	tenant, _ := catalog.Tenant("shop")
	m.Change(0, "nodes", "set-nodes", tenant.Revision, control.NodeChangeTo("shop", tenant.AllowedNodes, []string{"node-0", "node-1"}))
	for _, node := range []string{"node-0", "node-1"} {
		for _, scope := range []string{"", "shop"} {
			m.Change(0, "quota-"+node+"-"+scope, "set-node-quota", 0, tenancy.NodeLimit{Tenant: scope, Node: node, Capacity: workload.Resources{CPU: 1e9, Memory: 256 << 20}, Networks: 4, MaxConsumers: 8, PacketQueuePackets: 64, PacketQueueBytes: 128 << 10})
		}
	}
	lone := func(name, node, prefix string) tenancy.TUNDefinition {
		p := netip.MustParsePrefix(prefix)
		return tenancy.TUNDefinition{Tenant: "shop", Name: name, Members: []tenancy.TUNNode{{Node: node, Pools: []tenancy.Subnet{{ID: "main", Prefix: p, Gateway: p.Addr().Next(), MTU: 1280}}}}}
	}
	m.Change(0, "edge", "create-tun-network", resources().Networks.Revision(), lone("edge", "node-0", "10.241.10.0/24"))
	m.Change(0, "core", "create-tun-network", resources().Networks.Revision(), lone("core", "node-1", "10.241.20.0/24"))
	m.Change(0, "back", "create-tun-network", resources().Networks.Revision(), lone("back", "node-1", "10.241.30.0/24"))
	for _, other := range []string{"core", "back"} {
		m.Change(0, "link-"+other, "create-virtual-bridge", resources().Networks.Revision(), control.BridgeProposal{ID: "link-" + other, A: tenancy.BridgeEnd{Tenant: "shop", Network: "edge"}, B: tenancy.BridgeEnd{Tenant: "shop", Network: other}})
		if b, ok := resources().Networks.Bridge("shop", "link-"+other); !ok || b.Phase != tenancy.BridgeOpen {
			t.Fatal("bridge not open", other, b)
		}
	}
	view, err = m.Nodes[0].Engine().Read(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	projection, err := m.Policy.ProjectResources(view.State)
	if err != nil {
		t.Fatal(err)
	}
	views, err := managedTunnelViews(m.Policy.Cluster, view.State, projection)
	if err != nil {
		t.Fatal(err)
	}
	edge, core, back := tenancy.PacketNamespace("shop", "edge"), tenancy.PacketNamespace("shop", "core"), tenancy.PacketNamespace("shop", "back")
	x, y := engine.Owner(m.Policy.Cluster, m.Nodes[0].Identity.Public), engine.Owner(m.Policy.Cluster, m.Nodes[1].Identity.Public)
	if got := views[edge].acrossOwners(x); !slices.Equal(got, []string{y}) {
		t.Fatal("edge paths across", got)
	}
	paths, err := pathScopes(m.Policy.Cluster, view, views[edge], x, y)
	if err != nil || len(paths) != 2 {
		t.Fatalf("edge to node-1: %+v %v", paths, err)
	}
	for _, network := range []string{core, back} {
		i := slices.IndexFunc(paths, func(p scopedPath) bool { return p.across == network })
		if i < 0 {
			t.Fatalf("no edge path across %s: %+v", network, paths)
		}
		theirs, err := pathScopes(m.Policy.Cluster, view, views[network], y, x)
		if err != nil || len(theirs) != 1 || theirs[0].across != edge || string(theirs[0].scope) != string(paths[i].scope) || theirs[0].mtu != paths[i].mtu {
			t.Errorf("%s to node-0: %+v %v, edge has %s", network, theirs, err, paths[i].scope)
		}
	}
	if string(paths[0].scope) == string(paths[1].scope) {
		t.Fatal("the two paths share a scope")
	}
	// core and back are not bridged to each other
	for _, pair := range [][2]string{{core, back}, {back, core}} {
		for _, peer := range views[pair[0]].Across {
			if peer.Network == pair[1] {
				t.Errorf("%s reaches %s across: %+v", pair[0], pair[1], peer)
			}
		}
	}
	if got := views[edge].acrossPrefixes(x); !slices.Contains(got, netip.MustParsePrefix("10.241.20.0/24")) || !slices.Contains(got, netip.MustParsePrefix("10.241.30.0/24")) {
		t.Errorf("edge routes across: %v", got)
	}
	if got := views[core].acrossPrefixes(y); !slices.Equal(got, []netip.Prefix{netip.MustParsePrefix("10.241.10.0/24")}) {
		t.Errorf("core routes across: %v", got)
	}
	// node-1's one server address is its TUN's in core and in back: edge's
	// packet policy still takes both networks (it was refused, and edge
	// silently carried nothing across)
	packet := func(src, dst string) []byte {
		p := make([]byte, 1280)
		p[0] = 0x45
		binary.BigEndian.PutUint16(p[2:4], 1280)
		copy(p[12:16], netip.MustParseAddr(src).AsSlice())
		copy(p[16:20], netip.MustParseAddr(dst).AsSlice())
		return p
	}
	for name, view := range views {
		if view.AcrossRefused != "" {
			t.Errorf("%s refused its bridges: %s", name, view.AcrossRefused)
		}
	}
	a, b := m.Nodes[0].Identity.Public, m.Nodes[1].Identity.Public
	for _, dst := range []string{"10.241.20.1", "10.241.30.1"} {
		if _, err := views[edge].Packets.Outbound(a, network.NetworkID(m.Policy.Cluster, edge), 1280, packet("10.241.10.1", dst)); err != nil {
			t.Errorf("edge to %s: %v", dst, err)
		}
	}
	for network_, src := range map[string]string{core: "10.241.20.1", back: "10.241.30.1"} {
		if _, err := views[network_].Packets.Outbound(b, network.NetworkID(m.Policy.Cluster, network_), 1280, packet(src, "10.241.10.1")); err != nil {
			t.Errorf("%s to edge: %v", network_, err)
		}
	}
	// core and back still do not reach each other
	if _, err := views[core].Packets.Outbound(b, network.NetworkID(m.Policy.Cluster, core), 1280, packet("10.241.20.1", "10.241.30.1")); err == nil {
		t.Error("core reached back")
	}
}

// A peer's paths across open bridges are keyed by that network's ID; its
// path in this network stays Path.
func TestPeerPathsAcrossByNetwork(t *testing.T) {
	cluster, owner := [32]byte{3}, [32]byte{4}
	path := func(wire byte) tunnelPath { return tunnelPath{PacketPeer: network.PacketPeer{WireKey: [32]byte{wire}}} }
	if _, ok := peerPaths(cluster, map[pathKey]tunnelPath{{owner: [32]byte{5}}: path(1)}, owner); ok {
		t.Fatal("another owner's path")
	}
	same, ok := peerPaths(cluster, map[pathKey]tunnelPath{{owner: owner}: path(1)}, owner)
	if !ok || same.WireKey != [32]byte{1} || same.Across != nil {
		t.Fatal("one path", same)
	}
	two, ok := peerPaths(cluster, map[pathKey]tunnelPath{{owner: owner, across: "b"}: path(2), {owner: owner, across: "a"}: path(1)}, owner)
	if !ok || two.WireKey != [32]byte{1} || len(two.Across) != 2 {
		t.Fatal("two paths across", two)
	}
	for _, name := range []string{"a", "b"} {
		if _, found := two.Across[network.NetworkID(cluster, name)]; !found {
			t.Fatal("no path across", name)
		}
	}
}

// A widened policy refused for an address two owners share names it.
func TestAcrossConflictNamesTheAddress(t *testing.T) {
	cluster := [32]byte{3}
	views := map[string]tunnelView{"t/a": {}, "t/b": {}}
	a, b := network.NetworkID(cluster, "t/a"), network.NetworkID(cluster, "t/b")
	address := netip.MustParseAddr("10.9.0.2")
	got := acrossConflict(cluster, views, []network.Endpoint{{Owner: [32]byte{0xaa}, Network: a, ID: [16]byte{1}, Address: address}, {Owner: [32]byte{0xbb}, Network: b, ID: [16]byte{2}, Address: address}})
	if got != "address conflict: 10.9.0.2 is aa000000's in t/a and bb000000's in t/b" {
		t.Fatal(got)
	}
}
