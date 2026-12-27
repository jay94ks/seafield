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

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload"
)

// Two networks of one tenant, each on its own server: the servers grant each
// other a TUN path and the networks' packet policies take each other's
// endpoints only while a virtual bridge between them is open, not once it
// is closing.
func TestOpenVirtualBridgeGrantsTheOtherNetworksServer(t *testing.T) {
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
	edge, core := tenancy.PacketNamespace("shop", "edge"), tenancy.PacketNamespace("shop", "core")
	packet := func(src, dst string) []byte {
		p := make([]byte, 1280)
		p[0] = 0x45
		binary.BigEndian.PutUint16(p[2:4], 1280)
		copy(p[12:16], netip.MustParseAddr(src).AsSlice())
		copy(p[16:20], netip.MustParseAddr(dst).AsSlice())
		return p
	}
	check := func(open, grant bool) {
		t.Helper()
		view, err := m.Nodes[0].Engine().Read(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		a, b := m.Nodes[0].Identity.Public, m.Nodes[1].Identity.Public
		if managedTunnelGrant(view.State, a, b, m.Policy) != grant || managedTunnelGrant(view.State, b, a, m.Policy) != grant {
			t.Errorf("grant, open=%v", open)
		}
		projection, err := m.Policy.ProjectResources(view.State)
		if err != nil {
			t.Fatal(err)
		}
		views, err := managedTunnelViews(m.Policy.Cluster, view.State, projection)
		if err != nil {
			t.Fatal(err)
		}
		_, err = views[edge].Packets.Outbound(a, network.NetworkID(m.Policy.Cluster, edge), 1280, packet("10.241.10.1", "10.241.20.1"))
		if (err == nil) != open {
			t.Errorf("edge to core, open=%v: %v", open, err)
		}
		_, err = views[core].Packets.Outbound(b, network.NetworkID(m.Policy.Cluster, core), 1280, packet("10.241.20.1", "10.241.10.1"))
		if (err == nil) != open {
			t.Errorf("core to edge, open=%v: %v", open, err)
		}
		// each TUN routes the other network's pool and opens a path to its
		// member, with the same scope from both sides
		x, y := engine.Owner(m.Policy.Cluster, a), engine.Owner(m.Policy.Cluster, b)
		if got := views[edge].acrossPrefixes(x); open != slices.Equal(got, []netip.Prefix{netip.MustParsePrefix("10.241.20.0/24")}) || !open && len(got) != 0 {
			t.Errorf("edge routes across, open=%v: %v", open, got)
		}
		if got := views[core].acrossOwners(y); open != slices.Equal(got, []string{x}) || !open && len(got) != 0 {
			t.Errorf("core paths across, open=%v: %v", open, got)
		}
		one, mtu, err := pathScope(m.Policy.Cluster, view, views[edge], x, y)
		other, _, otherErr := pathScope(m.Policy.Cluster, view, views[core], y, x)
		if open && (err != nil || otherErr != nil || mtu != 1280 || string(one) != string(other)) {
			t.Errorf("path scope across: %s %v / %s %v", one, err, other, otherErr)
		}
		if !open && (err == nil || otherErr == nil) {
			t.Errorf("path scope without a bridge: %s / %s", one, other)
		}
		// node-0's isolation lets the other network's pool through its
		// edge Bridge and TUN, both ways, only while the bridge is open
		isolation, err := m.Nodes[0].lockedIsolationSpec(view, projection)
		if err != nil {
			t.Fatal(err)
		}
		var link []network.IsolationAcross
		for _, a := range isolation.Across {
			if a.Protocol == 0 {
				link = append(link, a)
			}
		}
		if open != (len(link) == 1) {
			t.Errorf("isolation across, open=%v: %+v", open, isolation.Across)
		} else if open {
			a := link[0]
			if !a.Start || !a.Accept || !slices.Equal(a.Prefixes, []netip.Prefix{netip.MustParsePrefix("10.241.20.0/24")}) {
				t.Errorf("isolation across: %+v", a)
			}
		}
		if _, err := network.NormalizeIsolation(isolation); err != nil {
			t.Error("isolation does not normalize", err)
		}
	}
	check(false, false)
	m.Change(0, "link", "create-virtual-bridge", resources().Networks.Revision(), control.BridgeProposal{ID: "link", A: tenancy.BridgeEnd{Tenant: "shop", Network: "edge"}, B: tenancy.BridgeEnd{Tenant: "shop", Network: "core"}})
	if b, ok := resources().Networks.Bridge("shop", "link"); !ok || b.Phase != tenancy.BridgeOpen {
		t.Fatal("bridge not open", b)
	}
	check(true, true)
	// A one-way bridge on TCP 443 from edge to a third network on node-1:
	// edge's side may start, the other side only answers.
	m.Change(0, "back", "create-tun-network", resources().Networks.Revision(), lone("back", "node-1", "10.241.30.0/24"))
	m.Change(0, "oneway", "create-virtual-bridge", resources().Networks.Revision(), control.BridgeProposal{ID: "oneway", A: tenancy.BridgeEnd{Tenant: "shop", Network: "edge"}, B: tenancy.BridgeEnd{Tenant: "shop", Network: "back"},
		Direction: tenancy.BridgeAToB, Protocol: 6, Ports: []tenancy.Ports{{First: 443, Last: 443}}})
	for i, want := range []struct{ start, accept bool }{{true, false}, {false, true}} {
		view, err := m.Nodes[0].Engine().Read(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		projection, err := m.Policy.ProjectResources(view.State)
		if err != nil {
			t.Fatal(err)
		}
		isolation, err := m.Nodes[i].lockedIsolationSpec(view, projection)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, a := range isolation.Across {
			if a.Protocol == 6 {
				found = true
				if a.Start != want.start || a.Accept != want.accept || len(a.Ports) != 1 || a.Ports[0].First != 443 {
					t.Errorf("node-%d one-way across: %+v", i, a)
				}
			}
		}
		if !found {
			t.Errorf("node-%d has no one-way across: %+v", i, isolation.Across)
		}
	}
	// A network on both servers, bridged to edge: node-0 is in both, so its
	// edge TUN routes nothing across and its edge Bridge reaches the other
	// network through its own Bridge (its pool) and TUN (node-1's) there;
	// node-1 routes edge's pool through its TUN in that network.
	m.Change(0, "wide", "create-tun-network", resources().Networks.Revision(), tenancy.TUNDefinition{Tenant: "shop", Name: "wide", Members: []tenancy.TUNNode{
		{Node: "node-0", Pools: []tenancy.Subnet{{ID: "main", Prefix: netip.MustParsePrefix("10.241.40.0/24"), Gateway: netip.MustParseAddr("10.241.40.1"), MTU: 1280}}},
		{Node: "node-1", Pools: []tenancy.Subnet{{ID: "main", Prefix: netip.MustParsePrefix("10.241.50.0/24"), Gateway: netip.MustParseAddr("10.241.50.1"), MTU: 1280}}},
	}})
	m.Change(0, "widelink", "create-virtual-bridge", resources().Networks.Revision(), control.BridgeProposal{ID: "widelink", A: tenancy.BridgeEnd{Tenant: "shop", Network: "edge"}, B: tenancy.BridgeEnd{Tenant: "shop", Network: "wide"}})
	{
		view, err := m.Nodes[0].Engine().Read(ctx, false)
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
		x, y := engine.Owner(m.Policy.Cluster, m.Nodes[0].Identity.Public), engine.Owner(m.Policy.Cluster, m.Nodes[1].Identity.Public)
		wide := tenancy.PacketNamespace("shop", "wide")
		if got := views[edge].acrossPrefixes(x); slices.Contains(got, netip.MustParsePrefix("10.241.50.0/24")) || slices.Contains(got, netip.MustParsePrefix("10.241.40.0/24")) {
			t.Errorf("node-0 routes wide through its edge TUN: %v", got)
		}
		if got := views[wide].acrossPrefixes(y); !slices.Contains(got, netip.MustParsePrefix("10.241.10.0/24")) {
			t.Errorf("node-1 does not route edge through its wide TUN: %v", got)
		}
		isolation, err := m.Nodes[0].lockedIsolationSpec(view, projection)
		if err != nil {
			t.Fatal(err)
		}
		var through []string
		for _, a := range isolation.Across {
			for _, p := range a.Prefixes {
				if p.String() == "10.241.40.0/24" || p.String() == "10.241.50.0/24" {
					through = append(through, a.Tunnel[:2]+" "+p.String())
				}
			}
		}
		slices.Sort(through)
		if !slices.Equal(through, []string{"md 10.241.40.0/24", "mt 10.241.50.0/24"}) {
			t.Errorf("node-0 edge isolation across wide: %v", through)
		}
		if _, err := network.NormalizeIsolation(isolation); err != nil {
			t.Error(err)
		}
	}
	for _, id := range []string{"widelink", "oneway", "link"} {
		b, _ := resources().Networks.Bridge("shop", id)
		m.Change(0, "close-"+id, "close-virtual-bridge", b.Revision, control.BridgeSelection{Tenant: "shop", Owner: "shop", ID: id})
	}
	if b, ok := resources().Networks.Bridge("shop", "link"); ok && b.Phase == tenancy.BridgeOpen {
		t.Fatal("bridge still open", b)
	}
	check(false, true) // closing carries nothing; both servers are in wide
	// A closing bridge is reported closed once this server's TUN routes and
	// isolation exceptions for it are gone; another bridge of the same
	// network does not hold it.
	link, _ := resources().Networks.Bridge("shop", "link")
	prefix := netip.MustParsePrefix
	routes := func(ns string, p ...netip.Prefix) []network.TunnelSpec {
		return []network.TunnelSpec{{Network: ns, Routes: p, BridgeRoutes: p}}
	}
	isolation := func(own, other netip.Prefix) *network.IsolationSpec {
		return &network.IsolationSpec{Bridges: []network.IsolationBridge{{Device: "md0000000000aa", Prefixes: []netip.Prefix{own}, Managed: true}},
			Across: []network.IsolationAcross{{Bridge: "md0000000000aa", Tunnel: "mt0000000000aa", Prefixes: []netip.Prefix{other}}}}
	}
	networks := resources().Networks
	for name, c := range map[string]struct {
		tunnels   []network.TunnelSpec
		isolation *network.IsolationSpec
		carried   bool
	}{
		"nothing":              {nil, nil, false},
		"edge TUN routes core": {routes(edge, prefix("10.241.20.0/24")), nil, true},
		"core TUN routes edge": {routes(core, prefix("10.241.10.0/24")), nil, true},
		"edge TUN routes wide": {routes(edge, prefix("10.241.50.0/24")), nil, false},
		"edge Bridge to core":  {nil, isolation(prefix("10.241.10.0/24"), prefix("10.241.20.0/24")), true},
		"edge Bridge to wide":  {nil, isolation(prefix("10.241.10.0/24"), prefix("10.241.50.0/24")), false},
		"wide Bridge to edge":  {nil, isolation(prefix("10.241.40.0/24"), prefix("10.241.10.0/24")), false},
		"core Bridge to edge":  {nil, isolation(prefix("10.241.20.0/24"), prefix("10.241.10.0/24")), true},
	} {
		if got := bridgeCarriedBy(networks, link, c.tunnels, c.isolation); got != c.carried {
			t.Errorf("%s: carried=%v", name, got)
		}
	}
}

// lockedIsolationSpec is the spec as the owner's passes build it: the node
// applies its own isolation while the test reads, under the same mutex.
func (r *Runtime) lockedIsolationSpec(v cluster.View, projection control.ResourceProjection) (network.IsolationSpec, error) {
	r.isolationMu.Lock()
	defer r.isolationMu.Unlock()
	return r.buildIsolationSpec(v, projection, false)
}
