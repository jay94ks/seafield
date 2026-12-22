// SPDX-License-Identifier: Apache-2.0

package app

import (
	"net/netip"
	"strconv"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// The domain permit of an app slot ends when the host is delegated away:
// the gateway stops serving the slot and the backend grant table closes for
// it, at the next tree revision (the app keeps running).
func TestARevokedDomainPermitStopsServingAndGranting(t *testing.T) {
	// hsim's app slot under shop.example.com, the host placed on vps-1.
	tr := grantTree(t, []tree.Place{{Node: "vps-1"}})
	hostID := tree.PointID(tree.PointHost, tree.Address{Host: "shop.example.com"})
	p := tr.Points[hostID]
	granted := func(tr tree.Tree) bool {
		self, other := [32]byte{1}, [32]byte{2}
		_, ok := buildGrantTable(grantPlacement(tr), keys, grantProjection(self, other, false), self, grantNow).allows("vps-1", vpsKey, gwReq, grantNow)
		return ok
	}
	served := func(tr tree.Tree) bool {
		m := tree.Build(tr).Match("shop.example.com", 443, "/")
		return m.Slot != "" && tree.Build(tr).Placed(m, "vps-1", "")
	}
	if !served(tr) || !granted(tr) {
		t.Fatal("not served or not granted while the tenant holds the host")
	}
	// The host is delegated to another tenant: hsim's permit is gone.
	p.Owner = tree.Owner{Kind: tree.OwnerTenant, Tenant: "other"}
	tr.Points[hostID] = p
	if served(tr) {
		t.Error("the gateway still serves the slot of a tenant that lost the host")
	}
	if granted(tr) {
		t.Error("the grant table still grants the backend of a slot without permit")
	}
}

type portSet map[string]bool

func (p portSet) Allows(tenant, node string, port uint16) bool {
	return p[tenant+"/"+node+"/"+strconv.Itoa(int(port))]
}
func (portSet) Checked(string, string) string { return "" }

// A tcp seat has no domain: the port grant is its permit. Revoking the grant
// closes the seat's backend path with it, and granting again opens it.
func TestARevokedPortGrantClosesTheSeatsBackendPath(t *testing.T) {
	a := tree.Address{Proto: "tcp", Node: "vps-1", Ports: []uint16{5432}}
	id := tree.SlotID(a, false, "")
	tr := tree.Tree{Points: map[string]tree.Point{}, Slots: map[string]tree.Slot{id: {
		ID: id, Address: a, Kind: tree.SlotBalance, Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: "hsim"},
		Entries: []tree.Entry{{ID: "db", Target: tree.Target{Kind: tree.TargetApp, Tenant: "hsim", Name: "db", Service: "pg"}}},
	}}}
	key := entryKey("hsim", "db", "pg")
	if r := grantPlacementFor(tr, portSet{"hsim/vps-1/5432": true}); !r.activeL4[key] {
		t.Fatal("the granted seat does not open its backends")
	}
	for name, ports := range map[string]tree.PortGrants{"revoked": portSet{}, "another port": portSet{"hsim/vps-1/5433": true}, "no book": nil} {
		if r := grantPlacementFor(tr, ports); r.activeL4[key] {
			t.Errorf("%s: the seat's backends are still open", name)
		}
	}
}

// A node whose committed gateway record switches both gateways off serves no
// ingress, so it reaches no backend, as a placed node and as the node that
// runs the listener. Turning one gateway on opens it again at the next
// refresh; a node with no record is not judged (only its node.yaml knows).
func TestANodeWithBothGatewaysOffReachesNoBackend(t *testing.T) {
	self, other := [32]byte{1}, [32]byte{2}
	table := func(off func(string) bool) *grantTable {
		reach := grantPlacement(grantTree(t, []tree.Place{{Node: "vps-1"}}))
		reach.roleOff = off
		return buildGrantTable(reach, keys, grantProjection(self, other, false), self, grantNow)
	}
	if _, ok := table(nil).allows("vps-1", vpsKey, gwReq, grantNow); !ok {
		t.Fatal("the placed node is refused with no role judgement")
	}
	if _, ok := table(func(n string) bool { return n == "vps-1" }).allows("vps-1", vpsKey, gwReq, grantNow); ok {
		t.Fatal("a node with its gateways off still reaches the backend")
	}
	if _, ok := table(func(n string) bool { return n != "vps-1" }).allows("vps-1", vpsKey, gwReq, grantNow); !ok {
		t.Fatal("another node's role switched the placed node off")
	}
}

func TestGatewaysOffReadsTheCommittedRecords(t *testing.T) {
	on := ingress.GatewayConfiguration{Local: ingress.Gateway{Enabled: true}}
	b := control.IngressManagement{NodeGatewaysRecords: []control.NodeGatewaysRecord{
		{Node: "a"}, {Node: "b", Configuration: on}, {Node: "c", Configuration: ingress.GatewayConfiguration{External: ingress.Gateway{Enabled: true}}},
	}}
	off := gatewaysOff(b)
	if !off("a") || off("b") || off("c") || off("no-record") {
		t.Fatalf("a=%v b=%v c=%v none=%v", off("a"), off("b"), off("c"), off("no-record"))
	}
}

// The gateway record decides domain ingress only. A node used for tcp/udp
// (or VPN) has both gateways off and still serves its seats, so its seat's
// backends stay open, while a domain slot of the same node is closed; and a
// revoked port grant closes the seat as well.
func TestGatewaysOffClosesDomainIngressButNotTcpSeats(t *testing.T) {
	self, other, gateway := [32]byte{1}, [32]byte{2}, [32]byte(vpsKey)
	// Two apps on this node: db is reached through a tcp seat, web through
	// a domain slot. Both are served by the node "vps-1".
	p := grantProjection(self, other, false)
	web := p.Goals["ingress/hsim/web"]
	web.Goal.Owner = gateway
	p.Goals["ingress/hsim/web"] = web
	p.Goals["ingress/hsim/db"] = deployment.GoalResources{Goal: deployment.GoalCommand{Owner: gateway}, Ingress: &ingress.Spec{Tenant: "hsim", App: "db", DynamicBackends: true,
		Services: []ingress.Service{{ID: "pg", Backends: []ingress.BackendSpec{{Task: "db-1", Generation: 3, Address: netip.MustParseAddr("10.1.0.9"), Port: 5432}}}}}}
	p.Goals["db-1"] = deployment.GoalResources{Goal: deployment.GoalCommand{Owner: self}}
	tr := grantTree(t, nil) // the domain slot, targets hsim/web
	a := tree.Address{Proto: "tcp", Node: "vps-1", Ports: []uint16{5432}}
	id := tree.SlotID(a, false, "")
	tr.Slots[id] = tree.Slot{ID: id, Address: a, Kind: tree.SlotBalance, Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: "hsim"},
		Entries: []tree.Entry{{ID: "db", Target: tree.Target{Kind: tree.TargetApp, Tenant: "hsim", Name: "db", Service: "pg"}}}}
	reachFor := func(ports tree.PortGrants) grantReach {
		r := grantPlacementFor(tr, ports)
		r.ownerNode = func(o [32]byte) (string, bool) { return "vps-1", o == gateway }
		r.roleOff = func(n string) bool { return n == "vps-1" }
		return r
	}
	qWeb := grantRequest{Schema: 1, Key: "ingress/hsim/web", Service: "web", Task: "web-1", Generation: 7}
	qDB := grantRequest{Schema: 1, Key: "ingress/hsim/db", Service: "pg", Task: "db-1", Generation: 3}
	open := func(r grantReach, q grantRequest) bool {
		_, ok := buildGrantTable(r, keys, p, self, grantNow).allows("vps-1", vpsKey, q, grantNow)
		return ok
	}
	granted := portSet{"hsim/vps-1/5432": true}
	if !open(reachFor(granted), qDB) {
		t.Error("a node with both gateways off lost the backend of its tcp seat")
	}
	if open(reachFor(granted), qWeb) {
		t.Error("a node with both gateways off still reaches a domain slot's backend")
	}
	if open(reachFor(portSet{}), qDB) || open(reachFor(portSet{}), qWeb) {
		t.Error("with the port grant revoked something is still open")
	}
}
