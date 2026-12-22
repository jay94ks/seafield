// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"net/netip"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/tenancy"
)

func TestJoinTUNNetworkAddsAServerWithoutRewritingTheOthers(t *testing.T) {
	f, _, _ := managedDNSProjectionFixture(t)
	pool := func(prefix, gateway string) []tenancy.Subnet {
		return []tenancy.Subnet{{ID: "pool", Prefix: netip.MustParsePrefix(prefix), Gateway: netip.MustParseAddr(gateway), MTU: 1280}}
	}
	lone := tenancy.TUNDefinition{Tenant: "tenant", Name: "edge", Members: []tenancy.TUNNode{{Node: "node-a", Pools: pool("10.81.1.0/24", "10.81.1.1")}}}
	resources, _ := f.p.Resources(f.s)
	managedDNSChange(t, f, "edge-create", "create-tun-network", resources.Networks.Revision(), lone, state.Applied)
	bridgeA := (tenancy.SourceIdentity{Kind: "bridge", Tenant: "tenant", Network: "edge", Node: "node-a"}).Key()
	before := f.s.Objects(tenancy.ManagedNetworkSourcePrefix)
	resources, _ = f.p.Resources(f.s)
	join := NetworkJoin{Tenant: "tenant", Name: "edge", Member: tenancy.TUNNode{Node: "node-b", Pools: pool("10.81.2.0/24", "10.81.2.1")}}
	managedDNSChange(t, f, "edge-join", "join-tun-network", resources.Networks.Revision(), join, state.Applied)
	tunA := (tenancy.SourceIdentity{Kind: "tun", Tenant: "tenant", Network: "edge", Node: "node-a"}).Key()
	for key, old := range before {
		now := f.s.Object(key)
		if key == tunA {
			// The lone member's TUN gets the joiner's routes in place.
			if now.Generation != old.Generation || now.Revision <= old.Revision || !now.Present {
				t.Fatal("the existing TUN was replaced instead of rewritten", now, old)
			}
			continue
		}
		if now != old {
			t.Fatal("an existing source was rewritten", key)
		}
	}
	if !before[bridgeA].Present || !before[tunA].Present {
		t.Fatal("fixture has no lone bridge and TUN")
	}
	for _, s := range []tenancy.SourceIdentity{{Kind: "bridge", Node: "node-b"}, {Kind: "tun", Node: "node-a"}, {Kind: "tun", Node: "node-b"}} {
		s.Tenant, s.Network = "tenant", "edge"
		if !f.s.Object(s.Key()).Present {
			t.Fatal("missing source after join", s.Key())
		}
	}
	resources, _ = f.p.Resources(f.s)
	managedDNSChange(t, f, "edge-join-again", "join-tun-network", resources.Networks.Revision(), join, state.ConditionFailed)
}

func TestLeaveTUNNetworkRemovesOneServerAndRewritesOnlyTheOthersRoutes(t *testing.T) {
	f, b, _ := managedDNSProjectionFixture(t)
	pool := func(prefix, gateway string) []tenancy.Subnet {
		return []tenancy.Subnet{{ID: "pool", Prefix: netip.MustParsePrefix(prefix), Gateway: netip.MustParseAddr(gateway), MTU: 1280}}
	}
	lone := tenancy.TUNDefinition{Tenant: "tenant", Name: "edge", Members: []tenancy.TUNNode{{Node: "node-a", Pools: pool("10.81.1.0/24", "10.81.1.1")}}}
	r, _ := f.p.Resources(f.s)
	managedDNSChange(t, f, "edge-create", "create-tun-network", r.Networks.Revision(), lone, state.Applied)
	r, _ = f.p.Resources(f.s)
	managedDNSChange(t, f, "edge-join", "join-tun-network", r.Networks.Revision(), NetworkJoin{Tenant: "tenant", Name: "edge", Member: tenancy.TUNNode{Node: "node-b", Pools: pool("10.81.2.0/24", "10.81.2.1")}}, state.Applied)
	key := func(kind, node string) string {
		return (tenancy.SourceIdentity{Kind: kind, Tenant: "tenant", Network: "edge", Node: node}).Key()
	}
	bridgeA, tunA := f.s.Object(key("bridge", "node-a")), f.s.Object(key("tun", "node-a"))
	r, _ = f.p.Resources(f.s)
	leaving, _ := r.Networks.NamedNetwork("tenant", "edge", "node-b")
	managedDNSChange(t, f, "edge-drain-b", "drain-network", leaving.Revision, NetworkSelection{Tenant: "tenant", ID: leaving.ID}, state.Applied)
	r, _ = f.p.Resources(f.s)
	if _, ok := r.Networks.NamedNetwork("tenant", "edge", "node-a"); !ok {
		t.Fatal("a member leaving closed admission on the other server")
	}
	drained, _ := r.Networks.Network("tenant", leaving.ID)
	closure := tenancy.NetworkClosure{Cluster: f.p.Cluster, Tenant: "tenant", Network: leaving.ID, Node: "node-b", Owner: leaving.Owner, Generation: leaving.Generation, Revision: drained.Revision, NativeGone: true}
	closure.Signature = ed25519.Sign(b, tenancy.NetworkClosureBytes(closure))
	managedDNSChange(t, f, "edge-leave-b", "leave-tun-network", drained.Revision, closure, state.Applied)
	if f.s.Object(key("bridge", "node-a")) != bridgeA {
		t.Fatal("the staying member's bridge was rewritten")
	}
	now := f.s.Object(key("tun", "node-a"))
	if !now.Present || now.Generation != tunA.Generation || now.Revision <= tunA.Revision {
		t.Fatal("the staying member's TUN was replaced instead of rewritten in place")
	}
	view, err := f.p.ProjectResources(f.s)
	if err != nil {
		t.Fatal(err)
	}
	edge := 0
	for _, n := range view.Resources.Networks.AllNetworks() {
		if n.Logical == "edge" {
			edge++
		}
	}
	if edge != 1 {
		t.Fatal("edge members after leave", edge)
	}
	for _, kind := range []string{"bridge", "tun"} {
		source, found := view.ManagedSources[key(kind, "node-b")]
		if !found || source.Closed == nil || f.s.Object(key(kind, "node-b")).Present {
			t.Fatal("the leaving member's source is not a closed archive", kind)
		}
	}
	if tun := view.ManagedSources[key("tun", "node-a")].Tunnel; tun == nil || len(tun.Routes) != 0 {
		t.Fatal("the staying member kept routes to the server that left")
	}
}

// set-network-toggle changes only the network data: a local network refuses
// a join until the toggle is off, and no native source is rewritten.
func TestSetNetworkToggleGatesJoinWithoutTouchingSources(t *testing.T) {
	f, _, _ := managedDNSProjectionFixture(t)
	pool := func(prefix, gateway string) []tenancy.Subnet {
		return []tenancy.Subnet{{ID: "pool", Prefix: netip.MustParsePrefix(prefix), Gateway: netip.MustParseAddr(gateway), MTU: 1280}}
	}
	lone := tenancy.TUNDefinition{Tenant: "tenant", Name: "edge", Toggles: []tenancy.NetworkToggle{tenancy.ToggleLocal}, Members: []tenancy.TUNNode{{Node: "node-a", Pools: pool("10.81.1.0/24", "10.81.1.1")}}}
	r, _ := f.p.Resources(f.s)
	managedDNSChange(t, f, "edge-create", "create-tun-network", r.Networks.Revision(), lone, state.Applied)
	join := NetworkJoin{Tenant: "tenant", Name: "edge", Member: tenancy.TUNNode{Node: "node-b", Pools: pool("10.81.2.0/24", "10.81.2.1")}}
	r, _ = f.p.Resources(f.s)
	managedDNSChange(t, f, "edge-join-local", "join-tun-network", r.Networks.Revision(), join, state.ConditionFailed)
	before := f.s.Objects(tenancy.ManagedNetworkSourcePrefix)
	r, _ = f.p.Resources(f.s)
	managedDNSChange(t, f, "edge-cross", "set-network-toggle", r.Networks.Revision(), NetworkToggleSet{Tenant: "tenant", Name: "edge", Toggle: tenancy.ToggleLocal}, state.Applied)
	for key, old := range before {
		if f.s.Object(key) != old {
			t.Fatal("the toggle rewrote a native source", key)
		}
	}
	r, _ = f.p.Resources(f.s)
	managedDNSChange(t, f, "edge-join", "join-tun-network", r.Networks.Revision(), join, state.Applied)
	r, _ = f.p.Resources(f.s)
	managedDNSChange(t, f, "edge-local-two", "set-network-toggle", r.Networks.Revision(), NetworkToggleSet{Tenant: "tenant", Name: "edge", Toggle: tenancy.ToggleLocal, On: true}, state.ConditionFailed)
}

func TestLeaveTUNNetworkOfTheLastServerDeletesTheNetwork(t *testing.T) {
	f, _, _ := managedDNSProjectionFixture(t)
	lone := tenancy.TUNDefinition{Tenant: "tenant", Name: "edge", Members: []tenancy.TUNNode{{Node: "node-a", Pools: []tenancy.Subnet{{ID: "pool", Prefix: netip.MustParsePrefix("10.81.1.0/24"), Gateway: netip.MustParseAddr("10.81.1.1"), MTU: 1280}}}}}
	r, _ := f.p.Resources(f.s)
	managedDNSChange(t, f, "edge-create", "create-tun-network", r.Networks.Revision(), lone, state.Applied)
	r, _ = f.p.Resources(f.s)
	m, _ := r.Networks.NamedNetwork("tenant", "edge", "node-a")
	managedDNSChange(t, f, "edge-drain", "drain-network", m.Revision, NetworkSelection{Tenant: "tenant", ID: m.ID}, state.Applied)
	r, _ = f.p.Resources(f.s)
	drained, _ := r.Networks.Network("tenant", m.ID)
	closure := tenancy.NetworkClosure{Cluster: f.p.Cluster, Tenant: "tenant", Network: m.ID, Node: "node-a", Owner: m.Owner, Generation: m.Generation, Revision: drained.Revision, NativeGone: true}
	closure.Signature = ed25519.Sign(f.node, tenancy.NetworkClosureBytes(closure))
	managedDNSChange(t, f, "edge-leave", "leave-tun-network", drained.Revision, closure, state.Applied)
	r, _ = f.p.Resources(f.s)
	if _, ok := r.Networks.Network("tenant", m.ID); ok {
		t.Fatal("the network stayed after its last server left")
	}
	for _, kind := range []string{"bridge", "tun"} {
		if f.s.Object((tenancy.SourceIdentity{Kind: kind, Tenant: "tenant", Network: "edge", Node: "node-a"}).Key()).Present {
			t.Fatal("source kept after the last server left", kind)
		}
	}
	// The same addresses are free again.
	managedDNSChange(t, f, "edge-again", "create-tun-network", r.Networks.Revision(), lone, state.Applied)
}

// set-network-packet-queue sets the queue of every member in place: no
// native source is rewritten, a value above a server's limit is refused with
// its own code, and the resource page shows the queue each server opens.
func TestSetNetworkPacketQueueInPlace(t *testing.T) {
	f, _, _ := managedDNSProjectionFixture(t)
	pool := func(prefix, gateway string) []tenancy.Subnet {
		return []tenancy.Subnet{{ID: "pool", Prefix: netip.MustParsePrefix(prefix), Gateway: netip.MustParseAddr(gateway), MTU: 1280}}
	}
	edge := tenancy.TUNDefinition{Tenant: "tenant", Name: "edge", PacketQueue: &tenancy.PacketQueue{Packets: 4, Bytes: 8192}, Members: []tenancy.TUNNode{{Node: "node-a", Pools: pool("10.81.1.0/24", "10.81.1.1")}, {Node: "node-b", Pools: pool("10.81.2.0/24", "10.81.2.1")}}}
	r, _ := f.p.Resources(f.s)
	over := edge
	over.PacketQueue = &tenancy.PacketQueue{Packets: 5, Bytes: 8192}
	managedDNSChange(t, f, "edge-over", "create-tun-network", r.Networks.Revision(), over, state.PacketQueueOverLimit)
	managedDNSChange(t, f, "edge-create", "create-tun-network", r.Networks.Revision(), edge, state.Applied)
	before := f.s.Objects(tenancy.ManagedNetworkSourcePrefix)
	set := &tenancy.PacketQueue{Packets: 2, Bytes: 4096}
	r, _ = f.p.Resources(f.s)
	managedDNSChange(t, f, "edge-queue-over", "set-network-packet-queue", r.Networks.Revision(), NetworkPacketQueueSet{Tenant: "tenant", Name: "edge", PacketQueue: &tenancy.PacketQueue{Packets: 2, Bytes: 8193}}, state.PacketQueueOverLimit)
	managedDNSChange(t, f, "edge-queue", "set-network-packet-queue", r.Networks.Revision(), NetworkPacketQueueSet{Tenant: "tenant", Name: "edge", PacketQueue: set}, state.Applied)
	for key, old := range before {
		if f.s.Object(key) != old {
			t.Fatal("the queue rewrote a native source", key)
		}
	}
	r, _ = f.p.Resources(f.s)
	catalog, _ := f.p.Catalog(f.s)
	rows, _, err := r.Page(catalog, "admin", "tenant", "")
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, e := range rows {
		if e.Network == nil || e.Network.Logical != "edge" {
			continue
		}
		seen++
		if e.Network.PacketQueue == nil || *e.Network.PacketQueue != *set || e.PacketQueue == nil || e.PacketQueue.QueuePackets != 2 || e.PacketQueue.QueueBytes != 4096 {
			t.Fatalf("%s: set %+v, opens %+v", e.Network.Node, e.Network.PacketQueue, e.PacketQueue)
		}
	}
	if seen != 2 {
		t.Fatal("edge members on the page", seen)
	}
	managedDNSChange(t, f, "edge-queue-clear", "set-network-packet-queue", r.Networks.Revision(), NetworkPacketQueueSet{Tenant: "tenant", Name: "edge"}, state.Applied)
	r, _ = f.p.Resources(f.s)
	for _, v := range r.Networks.AllNetworks() {
		if v.Logical == "edge" && v.PacketQueue != nil {
			t.Fatal("the queue was not cleared", v.Node)
		}
	}
}

// set-network-transit sets the relay setting of every member in place: no
// native source is rewritten, an exit list that is not valid is refused, the
// same setting again is a conflict, and clearing turns it off.
func TestSetNetworkTransitInPlace(t *testing.T) {
	f, _, _ := managedDNSProjectionFixture(t)
	pool := func(prefix, gateway string) []tenancy.Subnet {
		return []tenancy.Subnet{{ID: "pool", Prefix: netip.MustParsePrefix(prefix), Gateway: netip.MustParseAddr(gateway), MTU: 1280}}
	}
	edge := tenancy.TUNDefinition{Tenant: "tenant", Name: "edge", Members: []tenancy.TUNNode{{Node: "node-a", Pools: pool("10.82.1.0/24", "10.82.1.1")}, {Node: "node-b", Pools: pool("10.82.2.0/24", "10.82.2.1")}}}
	r, _ := f.p.Resources(f.s)
	managedDNSChange(t, f, "edge-create", "create-tun-network", r.Networks.Revision(), edge, state.Applied)
	before := f.s.Objects(tenancy.ManagedNetworkSourcePrefix)
	r, _ = f.p.Resources(f.s)
	set := func(id string, v *tenancy.NetworkTransit, want state.Code) {
		t.Helper()
		r, _ = f.p.Resources(f.s)
		managedDNSChange(t, f, id, "set-network-transit", r.Networks.Revision(), NetworkTransitSet{Tenant: "tenant", Name: "edge", Transit: v}, want)
	}
	// exit needs exits, auto takes none, an exit is named once
	set("tr-no-exits", &tenancy.NetworkTransit{Mode: tenancy.TransitExit}, state.ConditionFailed)
	set("tr-auto-exits", &tenancy.NetworkTransit{Mode: tenancy.TransitAuto, Exits: []string{"node-a"}}, state.ConditionFailed)
	set("tr-twice", &tenancy.NetworkTransit{Mode: tenancy.TransitExit, Exits: []string{"node-a", "node-a"}}, state.ConditionFailed)
	set("tr-mode", &tenancy.NetworkTransit{Mode: "always"}, state.ConditionFailed)
	want := &tenancy.NetworkTransit{Mode: tenancy.TransitExit, Exits: []string{"node-b", "node-a"}}
	set("tr-exit", want, state.Applied)
	for key, old := range before {
		if f.s.Object(key) != old {
			t.Fatal("the relay setting rewrote a native source", key)
		}
	}
	r, _ = f.p.Resources(f.s)
	seen := 0
	for _, v := range r.Networks.AllNetworks() {
		if v.Logical != "edge" {
			continue
		}
		seen++
		if v.Transit == nil || v.Transit.Mode != tenancy.TransitExit || len(v.Transit.Exits) != 2 || v.Transit.Exits[0] != "node-b" {
			t.Fatalf("%s holds %+v", v.Node, v.Transit)
		}
	}
	if seen != 2 {
		t.Fatal("members seen", seen)
	}
	// the same value again changes nothing and says so
	set("tr-same", want, state.ConditionFailed)
	set("tr-off", nil, state.Applied)
	r, _ = f.p.Resources(f.s)
	for _, v := range r.Networks.AllNetworks() {
		if v.Logical == "edge" && v.Transit != nil {
			t.Fatal("the setting was not turned off", v.Node)
		}
	}
}
