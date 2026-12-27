// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	sfcpforward "github.com/jay94ks/seafield/internal/sfcp/forward"
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/wait"
)

var (
	vpsKey   = sfcp.Identity{9}
	grantNow = time.Unix(1000, 0)
)

// keys is the committed membership of the test: vps-1 holds vpsKey now.
func keys(node string) (sfcp.Identity, bool) {
	if node == "vps-1" {
		return vpsKey, true
	}
	return sfcp.Identity{}, false
}

func grantTree(t *testing.T, places []tree.Place) tree.Tree {
	t.Helper()
	d := tree.Address{Host: "shop.example.com"}
	pid := tree.PointID(tree.PointHost, d)
	tr := tree.Tree{Points: map[string]tree.Point{pid: {ID: pid, Kind: tree.PointHost, Address: d, Domain: true, Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: "hsim"}, Placement: places}}, Slots: map[string]tree.Slot{}}
	a := tree.Address{Host: "shop.example.com", Path: "/"}
	id := tree.SlotID(a, false, "")
	tr.Slots[id] = tree.Slot{ID: id, Address: a, Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: "hsim"}, Kind: tree.SlotBalance, Entries: []tree.Entry{
		{ID: "web", Target: tree.Target{Kind: tree.TargetApp, Tenant: "hsim", Name: "web"}},
		{ID: "off", Off: true, Target: tree.Target{Kind: tree.TargetApp, Tenant: "hsim", Name: "off"}},
	}}
	return tr
}

func grantProjection(self, other [32]byte, suspended bool) control.ResourceProjection {
	good := ingress.BackendSpec{Task: "web-1", Generation: 7, Address: netip.MustParseAddr("10.1.0.5"), Port: 8080, Suspended: suspended}
	return control.ResourceProjection{Goals: map[string]deployment.GoalResources{
		"ingress/hsim/web": {Ingress: &ingress.Spec{Tenant: "hsim", App: "web", DynamicBackends: true, Services: []ingress.Service{{ID: "web", Backends: []ingress.BackendSpec{
			good,
			{Task: "web-2", Generation: 7, Address: netip.MustParseAddr("10.1.0.6"), Port: 8080},
		}}}}},
		"web-1": {Goal: deployment.GoalCommand{Owner: self}},
		"web-2": {Goal: deployment.GoalCommand{Owner: other}},
	}}
}

// The whitelist is derived per entry: only an explicitly placed node, only a
// backend this node owns and runs, only the generation Raft lists.
func TestBackendGrantAllowsOnlyAPlacedNodeAndALiveOwnedBackend(t *testing.T) {
	self, other := [32]byte{1}, [32]byte{2}
	placed := grantPlacement(grantTree(t, []tree.Place{{Node: "vps-1"}}))
	if len(placed.placed) != 1 || !placed.placed[entryKey("hsim", "web", "")]["vps-1"] || len(placed.placed[entryKey("hsim", "off", "")]) != 0 {
		t.Fatalf("placement: %v", placed.placed)
	}
	table := buildGrantTable(placed, keys, grantProjection(self, other, false), self, grantNow)
	q := grantRequest{Schema: 1, Key: "ingress/hsim/web", Service: "web", Task: "web-1", Generation: 7}
	if to, ok := table.allows("vps-1", vpsKey, q, grantNow); !ok || to.String() != "10.1.0.5:8080" {
		t.Fatalf("placed gateway refused: %v %v", to, ok)
	}
	for name, mutate := range map[string]func(*grantRequest){
		"other generation": func(q *grantRequest) { q.Generation = 6 },
		"other task":       func(q *grantRequest) { q.Task = "web-2" }, // owned by another node
		"other service":    func(q *grantRequest) { q.Service = "db" },
		"other key":        func(q *grantRequest) { q.Key = "ingress/hsim/other" },
	} {
		c := q
		mutate(&c)
		if _, ok := table.allows("vps-1", vpsKey, c, grantNow); ok {
			t.Fatalf("%s granted", name)
		}
	}
	if _, ok := table.allows("jay3", vpsKey, q, grantNow); ok {
		t.Fatal("a node that is not placed was granted")
	}
	if _, ok := buildGrantTable(placed, keys, grantProjection(self, other, true), self, grantNow).allows("vps-1", vpsKey, q, grantNow); ok {
		t.Fatal("a suspended backend was granted")
	}
}

// The requester is proven by its current Raft key, not by a node id: another
// key under the placed node's id, or a node whose entry is not a current
// member, is refused.
func TestBackendGrantNeedsTheCurrentRaftKey(t *testing.T) {
	self, other := [32]byte{1}, [32]byte{2}
	placed := grantPlacement(grantTree(t, []tree.Place{{Node: "vps-1"}}))
	table := buildGrantTable(placed, keys, grantProjection(self, other, false), self, grantNow)
	q := grantRequest{Schema: 1, Key: "ingress/hsim/web", Service: "web", Task: "web-1", Generation: 7}
	if _, ok := table.allows("vps-1", sfcp.Identity{8}, q, grantNow); ok {
		t.Fatal("a key that is not the node's current key was granted")
	}
	gone := func(string) (sfcp.Identity, bool) { return sfcp.Identity{}, false }
	if _, ok := buildGrantTable(placed, gone, grantProjection(self, other, false), self, grantNow).allows("vps-1", vpsKey, q, grantNow); ok {
		t.Fatal("a node that is no current member was granted")
	}
}

// A generation that drained is refused: a draining backend is not in the
// table, a row from an earlier pass is gone with the next one, and a table
// that stopped refreshing grants nothing.
func TestBackendGrantRefusesADrainedGeneration(t *testing.T) {
	self, other := [32]byte{1}, [32]byte{2}
	placed := grantPlacement(grantTree(t, []tree.Place{{Node: "vps-1"}}))
	q := grantRequest{Schema: 1, Key: "ingress/hsim/web", Service: "web", Task: "web-1", Generation: 7}
	live := grantProjection(self, other, false)
	before := buildGrantTable(placed, keys, live, self, grantNow)
	if _, ok := before.allows("vps-1", vpsKey, q, grantNow); !ok {
		t.Fatal("live backend refused")
	}
	drained := grantProjection(self, other, false)
	g := drained.Goals["ingress/hsim/web"]
	spec := *g.Ingress
	spec.Services = []ingress.Service{{ID: "web", Backends: []ingress.BackendSpec{{Task: "web-1", Generation: 7, Draining: true, Address: netip.MustParseAddr("10.1.0.5"), Port: 8080}}}}
	g.Ingress = &spec
	drained.Goals["ingress/hsim/web"] = g
	if to, ok := buildGrantTable(placed, keys, drained, self, grantNow).allows("vps-1", vpsKey, q, grantNow); !ok || to != netip.MustParseAddrPort("10.1.0.5:8080") {
		t.Fatal("a draining generation a gateway may not have heard of was refused", to, ok)
	}
	// beside its successor it still runs until the change is over
	spec.Services = []ingress.Service{{ID: "web", Backends: []ingress.BackendSpec{
		{Task: "web-1", Generation: 8, Address: netip.MustParseAddr("10.1.0.6"), Port: 8080}, spec.Services[0].Backends[0]}}}
	if to, ok := buildGrantTable(placed, keys, drained, self, grantNow).allows("vps-1", vpsKey, q, grantNow); !ok || to != netip.MustParseAddrPort("10.1.0.5:8080") {
		t.Fatal("an original beside its successor was refused", to, ok)
	}
	// the generation left the order: the next pass has no row for it
	gone := grantProjection(self, other, false)
	gg := gone.Goals["ingress/hsim/web"]
	gs := *gg.Ingress
	gs.Services = []ingress.Service{{ID: "web"}}
	gg.Ingress = &gs
	gone.Goals["ingress/hsim/web"] = gg
	if _, ok := buildGrantTable(placed, keys, gone, self, grantNow).allows("vps-1", vpsKey, q, grantNow); ok {
		t.Fatal("a generation that left the order was granted")
	}
	// the pass stalled: the old row is not used after the age limit
	if _, ok := before.allows("vps-1", vpsKey, q, grantNow.Add(grantTableMaxAge+time.Second)); ok {
		t.Fatal("a stale table granted")
	}
}

// No Placement, or a Place that names no node, grants nothing: a gateway
// must be named.
func TestBackendGrantNeedsANamedNode(t *testing.T) {
	for name, places := range map[string][]tree.Place{"none": nil, "any node": {{Gateway: "external"}}} {
		if got := grantPlacement(grantTree(t, places)).placed; len(got) != 0 {
			t.Fatalf("%s: %v", name, got)
		}
	}
}

// The backends a node reports and the ones a placed gateway may connect to
// come from one filter (ownedBackends): fed the same goal, the reported set
// is every owned backend and the grant set is exactly the live ones of it.
func TestBackendGrantAndReportShareOneBackendSet(t *testing.T) {
	self, other := [32]byte{1}, [32]byte{2}
	p := grantProjection(self, other, false)
	g := p.Goals["ingress/hsim/web"]
	spec := *g.Ingress
	spec.Services = []ingress.Service{{ID: "web", Backends: append(slices.Clone(spec.Services[0].Backends),
		ingress.BackendSpec{Task: "web-1", Generation: 8, Suspended: true, Address: netip.MustParseAddr("10.1.0.5"), Port: 8080},
		ingress.BackendSpec{Task: "web-1", Generation: 9, Draining: true, Address: netip.MustParseAddr("10.1.0.5"), Port: 8080})}}
	g.Ingress = &spec
	p.Goals["ingress/hsim/web"] = g
	type id struct {
		key, svc, task string
		gen            uint64
	}
	reported := map[id]bool{}
	live := map[id]bool{}
	for _, o := range ownedBackends(p, self) {
		k := id{o.Key, o.Service, o.Backend.Task, o.Backend.Generation}
		reported[k] = true
		if !o.Backend.Suspended {
			live[k] = true
		}
	}
	if len(reported) != 3 || len(live) != 2 {
		t.Fatalf("owned set: reported %v live %v", reported, live)
	}
	placed := grantPlacement(grantTree(t, []tree.Place{{Node: "vps-1"}}))
	table := buildGrantTable(placed, keys, p, self, grantNow)
	if len(table.backends) != len(live) {
		t.Fatalf("grant set %v, want the live subset %v", table.backends, live)
	}
	for k := range table.backends {
		if !live[id{k.key, k.service, k.task, k.generation}] {
			t.Fatalf("grant row %v is not in the shared live set", k)
		}
	}
}

// The table is refreshed by a loop of its own, apart from the module steps
// (so no slow or failing step holds it back), at least every 10 s, well inside
// the 30 s the table is trusted for.
func TestGrantTableHasItsOwnLoop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := &Runtime{ctx: ctx, waits: wait.NewHub()}
	for _, s := range r.moduleStepLoop().Steps {
		if s.Name == "ingress-grants" || s.Name == "route-gates" {
			t.Fatalf("%s is a module step", s.Name)
		}
	}
	steps := r.grantLoop().Steps
	if len(steps) != 1 || steps[0].Name != "ingress-grants" || steps[0].Drift == 0 || steps[0].Drift > grantTableMaxAge/3 {
		t.Fatalf("grant loop: %+v", steps)
	}
}

// A gateway-only node's own goal (Spec.ViaGrant, owned by the gateway itself)
// lists the backends of the task nodes: the owner side reports them to that
// gateway as granted and the grant table lets the placed gateway connect.
func TestBackendGrantServesAGatewayOwnedViaGrantGoal(t *testing.T) {
	self, gateway := [32]byte{1}, [32]byte(vpsKey)
	p := grantProjection(self, [32]byte{2}, false)
	g := p.Goals["ingress/hsim/web"]
	g.Goal.Owner = gateway
	g.Ingress.ViaGrant = true
	p.Goals["ingress/hsim/web"] = g
	owned := ownedBackends(p, self)
	if len(owned) != 1 || !owned[0].ViaGrant || owned[0].Gateway != gateway {
		t.Fatalf("owned backends: %+v", owned)
	}
	if b := grantedBackend(owned[0], self); b.Address.IsValid() || b.Grant == nil || b.Grant.Key != "ingress/hsim/web" {
		t.Fatalf("granted backend: %+v", b)
	}
	placed := grantPlacement(grantTree(t, []tree.Place{{Node: "vps-1"}}))
	table := buildGrantTable(placed, keys, p, self, grantNow)
	q := grantRequest{Schema: 1, Key: "ingress/hsim/web", Service: "web", Task: "web-1", Generation: 7}
	if to, ok := table.allows("vps-1", vpsKey, q, grantNow); !ok || to.String() != "10.1.0.5:8080" {
		t.Fatalf("the gateway that owns the goal was refused: %v %v", to, ok)
	}
}

// The node that runs the listener reaches the backends its own goal lists
// under its committed key, with no Placement and with no tree slot at all (a
// gateway-only line), also while the entry or slot is only switched off; it
// does not when the slot lost its place.
func TestBackendGrantTheListenerNodeReachesItsOwnGoalUnderItsCommittedKey(t *testing.T) {
	self, gateway := [32]byte{1}, [32]byte(vpsKey)
	p := grantProjection(self, [32]byte{2}, false)
	g := p.Goals["ingress/hsim/web"]
	g.Goal.Owner = gateway
	p.Goals["ingress/hsim/web"] = g
	owner := func(o [32]byte) (string, bool) { return "vps-1", o == gateway }
	reach := grantReach{ownerNode: owner}
	q := grantRequest{Schema: 1, Key: "ingress/hsim/web", Service: "web", Task: "web-1", Generation: 7}
	table := buildGrantTable(reach, keys, p, self, grantNow)
	if to, ok := table.allows("vps-1", vpsKey, q, grantNow); !ok || to.String() != "10.1.0.5:8080" {
		t.Fatalf("the listener node with no tree slot was refused: %v %v", to, ok)
	}
	if _, ok := table.allows("vps-1", sfcp.Identity{7}, q, grantNow); ok {
		t.Fatal("another key was allowed")
	}
	// the entry is only switched off (no Placement entry, not shut): still reached
	if _, ok := buildGrantTable(grantPlacementWithOwner(grantOffTree(t), owner), keys, p, self, grantNow).allows("vps-1", vpsKey, q, grantNow); !ok {
		t.Fatal("a switched-off entry stopped the listener node's health check")
	}
	// the slot lost its place: refused
	shut := grantReach{ownerNode: owner, lost: map[string]bool{entryKey("hsim", "web", "web"): true}}
	if _, ok := buildGrantTable(shut, keys, p, self, grantNow).allows("vps-1", vpsKey, q, grantNow); ok {
		t.Fatal("a listener node reached the backends of an entry whose slot lost its place")
	}
	// one lost address of two does not stop the other; a lost whole-app entry
	// does not stop a service that has a kept entry of its own
	oneOfTwo := grantReach{ownerNode: owner, lost: map[string]bool{entryKey("hsim", "web", "web"): true}, kept: map[string]bool{entryKey("hsim", "web", "web"): true}}
	if _, ok := buildGrantTable(oneOfTwo, keys, p, self, grantNow).allows("vps-1", vpsKey, q, grantNow); !ok {
		t.Fatal("one lost address stopped the other one")
	}
	wholeApp := grantReach{ownerNode: owner, lost: map[string]bool{entryKey("hsim", "web", ""): true}, kept: map[string]bool{entryKey("hsim", "web", "web"): true}}
	if _, ok := buildGrantTable(wholeApp, keys, p, self, grantNow).allows("vps-1", vpsKey, q, grantNow); !ok {
		t.Fatal("a lost whole-app entry stopped a service that kept its own")
	}
	wholeAppOnly := grantReach{ownerNode: owner, lost: map[string]bool{entryKey("hsim", "web", ""): true}}
	if _, ok := buildGrantTable(wholeAppOnly, keys, p, self, grantNow).allows("vps-1", vpsKey, q, grantNow); ok {
		t.Fatal("a lost whole-app entry with nothing kept was allowed")
	}
	// the goal's owner key belongs to no member any more
	gone := grantReach{ownerNode: func([32]byte) (string, bool) { return "", false }}
	if _, ok := buildGrantTable(gone, keys, p, self, grantNow).allows("vps-1", vpsKey, q, grantNow); ok {
		t.Fatal("an owner key that names no member was allowed")
	}
	// a node that is not a current member (no committed key) is refused
	if _, ok := buildGrantTable(reach, func(string) (sfcp.Identity, bool) { return sfcp.Identity{}, false }, p, self, grantNow).allows("vps-1", vpsKey, q, grantNow); ok {
		t.Fatal("a node with no committed key was allowed")
	}
}

func grantPlacementWithOwner(r grantReach, owner func([32]byte) (string, bool)) grantReach {
	r.ownerNode = owner
	return r
}

// grantOffTree is grantPlacement of a tree whose only entry is switched off.
func grantOffTree(t *testing.T) grantReach {
	tr := grantTree(t, []tree.Place{{Node: "vps-1"}})
	for id, slot := range tr.Slots {
		for i := range slot.Entries {
			slot.Entries[i].Off = true
		}
		tr.Slots[id] = slot
	}
	return grantPlacement(tr)
}

// A peer's contact wakes the grant step: the member features the table depends
// on are learned from it.
func TestPeerContactWakesGrantStep(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := &Runtime{ctx: ctx, waits: wait.NewHub()}
	var on []wait.Source
	for _, s := range r.grantLoop().Steps {
		if s.Name == "ingress-grants" {
			on = s.On
		}
	}
	sub := r.waits.Watch("ingress-grants", on...)
	defer sub.Close()
	r.waits.Notify(wait.Contact, "peer")
	if why := sub.Reasons(); len(why) != 1 {
		t.Fatalf("contact did not wake the grant step: %v", why)
	}
}

// A missing or late table ends no open connection; a table that answers does.
func TestBackendGrantRecheckWaitsForAFreshTable(t *testing.T) {
	self, other := [32]byte{1}, [32]byte{2}
	placed := grantPlacement(grantTree(t, []tree.Place{{Node: "vps-1"}}))
	table := buildGrantTable(placed, keys, grantProjection(self, other, false), self, grantNow)
	q := grantRequest{Schema: 1, Key: "ingress/hsim/web", Service: "web", Task: "web-1", Generation: 7}
	var none *grantTable
	late := grantNow.Add(grantTableMaxAge + time.Second)
	if got := none.recheck("vps-1", vpsKey, q, grantNow); got != sfcpforward.Undecided {
		t.Fatal("no table:", got)
	}
	if got := table.recheck("vps-1", vpsKey, q, late); got != sfcpforward.Undecided {
		t.Fatal("late table:", got)
	}
	if got := table.recheck("vps-1", vpsKey, q, grantNow); got != "" {
		t.Fatal("allowed connection:", got)
	}
	if got := table.recheck("jay3", vpsKey, q, grantNow); got != grantDenied {
		t.Fatal("node not placed:", got)
	}
}

// The judge is per entry target and per committed key: a node placed for one
// service does not reach another service's backends; the end of a Placement
// is refused with the next table; after an identity rotation the old key is
// refused and the new one allowed.
func TestBackendGrantJudgesPerEntryAndCommittedKey(t *testing.T) {
	self := [32]byte{1}
	p := grantProjection(self, [32]byte{2}, false)
	q := grantRequest{Schema: 1, Key: "ingress/hsim/web", Service: "web", Task: "web-1", Generation: 7}
	reach := func(service, node string) grantReach {
		return grantReach{
			placed: map[string]map[string]bool{entryKey("hsim", "web", service): {node: true}},
		}
	}
	if _, ok := buildGrantTable(reach("web", "vps-1"), keys, p, self, grantNow).allows("vps-1", vpsKey, q, grantNow); !ok {
		t.Fatal("the node placed for this service was refused")
	}
	if _, ok := buildGrantTable(reach("db", "vps-1"), keys, p, self, grantNow).allows("vps-1", vpsKey, q, grantNow); ok {
		t.Fatal("a node placed for another service reached this service")
	}
	// the Placement ended: refused with the next table
	if _, ok := buildGrantTable(grantReach{}, keys, p, self, grantNow).allows("vps-1", vpsKey, q, grantNow); ok {
		t.Fatal("a node whose Placement ended was allowed")
	}
	// rotation: the committed key changes, the old session key is refused
	rotated := func(string) (sfcp.Identity, bool) { return sfcp.Identity{10}, true }
	table := buildGrantTable(reach("web", "vps-1"), rotated, p, self, grantNow)
	if _, ok := table.allows("vps-1", vpsKey, q, grantNow); ok {
		t.Fatal("the old key was allowed after a rotation")
	}
	if _, ok := table.allows("vps-1", sfcp.Identity{10}, q, grantNow); !ok {
		t.Fatal("the new key was refused after a rotation")
	}
}

// A service with two addresses where only one lost its place keeps serving
// through the other: the listener node is cut off only when no entry of the
// service kept its place.
func TestGrantReachOneLostAddressOfTwoKeepsTheOther(t *testing.T) {
	tr := grantTree(t, []tree.Place{{Node: "vps-1"}})
	d := tree.Address{Host: "lost.example.com"}
	pid := tree.PointID(tree.PointHost, d)
	tr.Points[pid] = tree.Point{ID: pid, Kind: tree.PointHost, Address: d, Domain: true, Owner: tree.Owner{Kind: tree.OwnerCluster}}
	a := tree.Address{Host: "lost.example.com", Path: "/"}
	id := tree.SlotID(a, false, "")
	tr.Slots[id] = tree.Slot{ID: id, Address: a, Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: "hsim"}, Kind: tree.SlotBalance, Entries: []tree.Entry{
		{ID: "web", Target: tree.Target{Kind: tree.TargetApp, Tenant: "hsim", Name: "web"}},
	}}
	reach := grantPlacement(tr)
	key := entryKey("hsim", "web", "")
	if !reach.lost[key] || !reach.kept[key] || reach.shutFor([]string{key}) {
		t.Fatalf("lost %v kept %v", reach.lost, reach.kept)
	}
	self := [32]byte{1}
	p := grantProjection(self, [32]byte{2}, false)
	g := p.Goals["ingress/hsim/web"]
	g.Goal.Owner = [32]byte(vpsKey)
	p.Goals["ingress/hsim/web"] = g
	reach.ownerNode = func(o [32]byte) (string, bool) { return "vps-1", o == [32]byte(vpsKey) }
	q := grantRequest{Schema: 1, Key: "ingress/hsim/web", Service: "web", Task: "web-1", Generation: 7}
	if _, ok := buildGrantTable(reach, keys, p, self, grantNow).allows("vps-1", vpsKey, q, grantNow); !ok {
		t.Fatal("the lost address stopped the one that kept its place")
	}
}
