// SPDX-License-Identifier: Apache-2.0

package app

import (
	"encoding/hex"
	"net/netip"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/config"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/ingress"

	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// Gateway role, step 1 (next-version/gateway-role.md): the behaviour of the
// grant table is pinned before the ViaGrant special cases are folded into one
// judge. Each test names what it pins; a test that fails after the fold is a
// change of behaviour that needs a reason.

var gwReq = grantRequest{Schema: 1, Key: "ingress/hsim/web", Service: "web", Task: "web-1", Generation: 7}

// A gateway that is placed reaches the backends of the goal and no other: a
// request that names another service of the same app, or a task the goal does
// not list, is refused. (A route to one service must not open another.)
func TestPinGatewayReachesOnlyTheBackendsOfTheGoalsService(t *testing.T) {
	self, other := [32]byte{1}, [32]byte{2}
	p := grantProjection(self, other, false)
	table := buildGrantTable(grantPlacement(grantTree(t, []tree.Place{{Node: "vps-1"}})), keys, p, self, grantNow)
	if _, ok := table.allows("vps-1", vpsKey, gwReq, grantNow); !ok {
		t.Fatal("the placed gateway was refused the route's backend")
	}
	for name, mut := range map[string]func(*grantRequest){
		"another service of the app":    func(q *grantRequest) { q.Service = "db" },
		"another task of the service":   func(q *grantRequest) { q.Task = "web-9" },
		"another goal":                  func(q *grantRequest) { q.Key = "ingress/hsim/other" },
		"a generation the goal lacks":   func(q *grantRequest) { q.Generation = 8 },
		"the backend another node owns": func(q *grantRequest) { q.Task = "web-2" },
	} {
		q := gwReq
		mut(&q)
		if _, ok := table.allows("vps-1", vpsKey, q, grantNow); ok {
			t.Errorf("%s was allowed", name)
		}
	}
}

// Revocation on the placed path takes effect at the next table build: the
// placement removed, the slot or its entry switched off.
func TestPinPlacedGatewayIsRefusedAtTheNextRefreshWhenPlacementEnds(t *testing.T) {
	self, other := [32]byte{1}, [32]byte{2}
	p := grantProjection(self, other, false)
	allowed := func(tr tree.Tree) bool {
		_, ok := buildGrantTable(grantPlacement(tr), keys, p, self, grantNow).allows("vps-1", vpsKey, gwReq, grantNow)
		return ok
	}
	if !allowed(grantTree(t, []tree.Place{{Node: "vps-1"}})) {
		t.Fatal("not allowed while placed")
	}
	if allowed(grantTree(t, nil)) {
		t.Error("allowed with the placement removed")
	}
	off := grantTree(t, []tree.Place{{Node: "vps-1"}})
	for id, s := range off.Slots {
		s.Off = true
		off.Slots[id] = s
	}
	if allowed(off) {
		t.Error("allowed with the slot off")
	}
	entryOff := grantTree(t, []tree.Place{{Node: "vps-1"}})
	for id, s := range entryOff.Slots {
		for i := range s.Entries {
			s.Entries[i].Off = true
		}
		entryOff.Slots[id] = s
	}
	if allowed(entryOff) {
		t.Error("allowed with the route's entry off")
	}
}

// The node that runs an entry's listener reaches the backends it lists while
// the slot and the entry are on, and keeps reaching them for their health
// check while either is switched off; deleting the line refuses it at the next
// refresh, like the end of a Placement does.
func TestListenerNodeIsRefusedAtTheNextRefreshWhenTheLineEnds(t *testing.T) {
	self, gateway := [32]byte{1}, [32]byte(vpsKey)
	p := grantProjection(self, [32]byte{2}, false)
	g := p.Goals["ingress/hsim/web"]
	g.Goal.Owner = gateway
	g.Ingress.ViaGrant = true
	p.Goals["ingress/hsim/web"] = g
	allowed := func(tr tree.Tree) bool {
		r := grantPlacement(tr)
		r.ownerNode = func(o [32]byte) (string, bool) { return "vps-1", o == gateway }
		_, ok := buildGrantTable(r, keys, p, self, grantNow).allows("vps-1", vpsKey, gwReq, grantNow)
		return ok
	}
	if !allowed(grantTree(t, nil)) {
		t.Fatal("not allowed while the line is on")
	}
	slotOff := grantTree(t, nil)
	for id, sl := range slotOff.Slots {
		sl.Off = true
		slotOff.Slots[id] = sl
	}
	entryOff := grantTree(t, nil)
	for id, sl := range entryOff.Slots {
		for i := range sl.Entries {
			sl.Entries[i].Off = true
		}
		entryOff.Slots[id] = sl
	}
	for name, tr := range map[string]tree.Tree{"slot off": slotOff, "entry off": entryOff} {
		if !allowed(tr) {
			t.Errorf("%s: the listener node cannot check its backends", name)
		}
	}
	if allowed(tree.Tree{}) {
		t.Error("line deleted: still allowed")
	}
}

// After an identity rotation the node's committed key is a new one while the
// goal still names the key it was planned under: the old key is refused, the
// new one allowed, whether the node is placed or only runs the listener.
func TestGatewayAfterIdentityRotationFollowsTheCommittedKey(t *testing.T) {
	self, oldKey := [32]byte{1}, sfcp.Identity{9}
	newKey := sfcp.Identity{10}
	rotated := func(node string) (sfcp.Identity, bool) {
		if node == "vps-1" {
			return newKey, true
		}
		return sfcp.Identity{}, false
	}
	p := grantProjection(self, [32]byte{2}, false)
	g := p.Goals["ingress/hsim/web"]
	g.Goal.Owner = [32]byte(oldKey)
	g.Ingress.ViaGrant = true
	p.Goals["ingress/hsim/web"] = g
	ownerNode := func(o [32]byte) (string, bool) { return "vps-1", o == [32]byte(oldKey) || o == [32]byte(newKey) }

	for name, tr := range map[string]tree.Tree{"placed": grantTree(t, []tree.Place{{Node: "vps-1"}}), "listener only": grantTree(t, nil)} {
		r := grantPlacement(tr)
		r.ownerNode = ownerNode
		table := buildGrantTable(r, rotated, p, self, grantNow)
		if _, ok := table.allows("vps-1", newKey, gwReq, grantNow); !ok {
			t.Errorf("%s: the node under its new committed key was refused", name)
		}
		if _, ok := table.allows("vps-1", oldKey, gwReq, grantNow); ok {
			t.Errorf("%s: the key the node no longer holds was allowed", name)
		}
	}
}

// Two lines of one app on two nodes, each pointing at another service: a node
// named on one line reaches that line's service and not the other's.
func TestGatewayReachIsPerEntryNotPerApp(t *testing.T) {
	self, other := [32]byte{1}, [32]byte{2}
	dbKey := sfcp.Identity{11}
	nodes := func(node string) (sfcp.Identity, bool) {
		switch node {
		case "vps-1":
			return vpsKey, true
		case "vps-2":
			return dbKey, true
		}
		return sfcp.Identity{}, false
	}
	p := grantProjection(self, other, false)
	g := p.Goals["ingress/hsim/web"]
	g.Ingress.Services = append(g.Ingress.Services, ingress.Service{ID: "db", Backends: []ingress.BackendSpec{{Task: "db-1", Generation: 7, Address: netip.MustParseAddr("10.1.0.7"), Port: 5432}}})
	p.Goals["ingress/hsim/web"] = g
	p.Goals["db-1"] = deployment.GoalResources{Goal: deployment.GoalCommand{Owner: self}}

	line := func(host, service string, node string) tree.Tree {
		a := tree.Address{Host: host}
		pid := tree.PointID(tree.PointHost, a)
		tr := tree.Tree{Points: map[string]tree.Point{pid: {ID: pid, Kind: tree.PointHost, Address: a, Domain: true, Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: "hsim"}, Placement: []tree.Place{{Node: node}}}}, Slots: map[string]tree.Slot{}}
		sa := tree.Address{Host: host, Path: "/"}
		id := tree.SlotID(sa, false, "")
		tr.Slots[id] = tree.Slot{ID: id, Address: sa, Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: "hsim"}, Kind: tree.SlotBalance, Entries: []tree.Entry{{ID: "e", Target: tree.Target{Kind: tree.TargetApp, Tenant: "hsim", Name: "web", Service: service}}}}
		return tr
	}
	a, b := line("a.example.com", "web", "vps-1"), line("b.example.com", "db", "vps-2")
	for id, pt := range b.Points {
		a.Points[id] = pt
	}
	for id, sl := range b.Slots {
		a.Slots[id] = sl
	}
	table := buildGrantTable(grantPlacement(a), nodes, p, self, grantNow)
	web := grantRequest{Schema: 1, Key: "ingress/hsim/web", Service: "web", Task: "web-1", Generation: 7}
	db := grantRequest{Schema: 1, Key: "ingress/hsim/web", Service: "db", Task: "db-1", Generation: 7}
	for _, c := range []struct {
		node string
		key  sfcp.Identity
		q    grantRequest
		want bool
	}{{"vps-1", vpsKey, web, true}, {"vps-1", vpsKey, db, false}, {"vps-2", dbKey, db, true}, {"vps-2", dbKey, web, false}} {
		if _, ok := table.allows(c.node, c.key, c.q, grantNow); ok != c.want {
			t.Errorf("%s -> %s: allowed %v, want %v", c.node, c.q.Service, ok, c.want)
		}
	}
}

// A normal deploy: the tree, the goal and the table arrive at different times.
// A gateway being added reaches nothing for one refresh at most (until the
// goal lists the backend), and a gateway being replaced keeps serving until
// its placement ends, so the successor is ready before the old one stops.
func TestGatewayBeingAddedOrReplacedFailsAtMostOneRefresh(t *testing.T) {
	self, other := [32]byte{1}, [32]byte{2}
	both := func(node string) (sfcp.Identity, bool) {
		switch node {
		case "vps-1":
			return vpsKey, true
		case "vps-2":
			return sfcp.Identity{11}, true
		}
		return sfcp.Identity{}, false
	}
	table := func(places []tree.Place, goal bool) *grantTable {
		p := grantProjection(self, other, false)
		if !goal {
			delete(p.Goals, "ingress/hsim/web") // the goal is not planned yet
		}
		return buildGrantTable(grantPlacement(grantTree(t, places)), both, p, self, grantNow)
	}
	ok := func(tb *grantTable, node string, key sfcp.Identity) bool {
		_, a := tb.allows(node, key, gwReq, grantNow)
		return a
	}
	vps2 := sfcp.Identity{11}
	// the tree names the new gateway first: refused until the goal lists the backend
	if ok(table([]tree.Place{{Node: "vps-1"}, {Node: "vps-2"}}, false), "vps-2", vps2) {
		t.Error("allowed before the goal lists the backend")
	}
	// next refresh: goal there, both placed: the old one still serves, the new one serves too
	both2 := table([]tree.Place{{Node: "vps-1"}, {Node: "vps-2"}}, true)
	if !ok(both2, "vps-1", vpsKey) || !ok(both2, "vps-2", vps2) {
		t.Error("the old gateway must keep serving next to its successor")
	}
	// the old placement ends: only then is the old one refused
	if ok(table([]tree.Place{{Node: "vps-2"}}, true), "vps-1", vpsKey) {
		t.Error("the replaced gateway was still allowed after its placement ended")
	}
}

// nodeIndex follows a key to its node before and after a rotation, and only
// for a full member.
func TestNodeIndexFollowsRotationAndSkipsNonMembers(t *testing.T) {
	oldKey, newKey := [32]byte{9}, [32]byte{10}
	d := membership.Directory{Entries: []membership.Entry{
		{Peer: config.Peer{ID: "vps-1", Key: hex.EncodeToString(oldKey[:])}, Phase: membership.Active,
			Keys: []lifecycle.IdentityTransition{{Proof: lifecycle.IdentityProof{Old: oldKey, New: newKey}}}},
		{Peer: config.Peer{ID: "gone", Key: hex.EncodeToString([]byte{7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7})}, Phase: membership.Learner},
	}}
	idx := nodeIndex(d)
	for _, k := range [][32]byte{oldKey, newKey} {
		if n, ok := idx[k]; !ok || n != "vps-1" {
			t.Errorf("key %x -> %q %v", k[:2], n, ok)
		}
	}
	var seven [32]byte
	for i := range seven {
		seven[i] = 7
	}
	if _, ok := idx[seven]; ok {
		t.Error("a key of a learner was mapped")
	}
	if _, ok := idx[[32]byte{1}]; ok {
		t.Error("an unknown key was mapped")
	}
}

// A whole-app entry being on lets the listener nodes in, but each holds only
// the exact service its own goal lists: the node that runs only the api
// listener cannot reach the web backends another node's goal lists.
func TestListenerNodeHoldsOnlyItsOwnServiceUnderAWholeAppEntry(t *testing.T) {
	self := [32]byte{1}
	webGW, apiGW := [32]byte(vpsKey), [32]byte{12}
	apiKey := sfcp.Identity(apiGW)
	nodeKey := func(node string) (sfcp.Identity, bool) {
		switch node {
		case "vps-1":
			return vpsKey, true
		case "vps-2":
			return apiKey, true
		}
		return sfcp.Identity{}, false
	}
	web := ingress.Service{ID: "web", Backends: []ingress.BackendSpec{{Task: "web-1", Generation: 7, Address: netip.MustParseAddr("10.1.0.5"), Port: 8080}}}
	api := ingress.Service{ID: "api", Backends: []ingress.BackendSpec{{Task: "api-1", Generation: 7, Address: netip.MustParseAddr("10.1.0.6"), Port: 9090}}}
	p := control.ResourceProjection{Goals: map[string]deployment.GoalResources{
		"ingress/hsim/web": {Goal: deployment.GoalCommand{Owner: webGW}, Ingress: &ingress.Spec{Tenant: "hsim", App: "web", DynamicBackends: true, ViaGrant: true, Services: []ingress.Service{web}}},
		"ingress/hsim/api": {Goal: deployment.GoalCommand{Owner: apiGW}, Ingress: &ingress.Spec{Tenant: "hsim", App: "web", DynamicBackends: true, ViaGrant: true, Services: []ingress.Service{api}}},
		"web-1":            {Goal: deployment.GoalCommand{Owner: self}},
		"api-1":            {Goal: deployment.GoalCommand{Owner: self}},
	}}
	reach := grantPlacement(grantTree(t, nil)) // a whole-app entry (no service) on, no Placement
	reach.ownerNode = func(o [32]byte) (string, bool) {
		switch o {
		case webGW:
			return "vps-1", true
		case apiGW:
			return "vps-2", true
		}
		return "", false
	}
	table := buildGrantTable(reach, nodeKey, p, self, grantNow)
	webReq := grantRequest{Schema: 1, Key: "ingress/hsim/web", Service: "web", Task: "web-1", Generation: 7}
	apiReq := grantRequest{Schema: 1, Key: "ingress/hsim/api", Service: "api", Task: "api-1", Generation: 7}
	for _, c := range []struct {
		node string
		key  sfcp.Identity
		q    grantRequest
		want bool
	}{{"vps-1", vpsKey, webReq, true}, {"vps-2", apiKey, apiReq, true}, {"vps-1", vpsKey, apiReq, false}, {"vps-2", apiKey, webReq, false}} {
		if _, ok := table.allows(c.node, c.key, c.q, grantNow); ok != c.want {
			t.Errorf("%s -> %s: allowed %v, want %v", c.node, c.q.Service, ok, c.want)
		}
	}
}

// A goal with routes names its services "service:port"; the tree's entry
// names the service alone, and the gateway still reaches the backend (the
// clusterfixture gateway tests found this).
func TestGatewayReachesAGoalWhoseServiceIDCarriesThePort(t *testing.T) {
	self, other := [32]byte{1}, [32]byte{2}
	p := grantProjection(self, other, false)
	g := p.Goals["ingress/hsim/web"]
	g.Ingress.Services[0].ID = "web:8080"
	p.Goals["ingress/hsim/web"] = g
	tr := grantTree(t, []tree.Place{{Node: "vps-1"}})
	for id, s := range tr.Slots {
		for i := range s.Entries {
			if s.Entries[i].ID == "web" {
				s.Entries[i].Target.Service = "web"
			}
		}
		tr.Slots[id] = s
	}
	q := grantRequest{Schema: 1, Key: "ingress/hsim/web", Service: "web:8080", Task: "web-1", Generation: 7}
	if _, ok := buildGrantTable(grantPlacement(tr), keys, p, self, grantNow).allows("vps-1", vpsKey, q, grantNow); !ok {
		t.Fatal("the placed gateway was refused for a goal service id with a port")
	}
	if routeService("web") != "web" || routeService("web:8080") != "web" {
		t.Fatal("routeService")
	}
}
