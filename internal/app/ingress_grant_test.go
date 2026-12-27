// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"net/netip"
	"slices"
	"strings"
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
	if len(placed.placed) != 1 || !placed.placed["hsim\x00web\x00"]["vps-1"] || len(placed.placed["hsim\x00off\x00"]) != 0 {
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
		if got := grantPlacement(grantTree(t, places)); len(got.placed) != 0 {
			t.Fatalf("%s: %v", name, got.placed)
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

// The table is refreshed by its own module step: it exists apart from the
// managed pass (so no step's error in that pass can skip it) and runs at
// least every 10 s, well inside the 30 s the table is trusted for.
func TestGrantTableHasItsOwnRefreshStep(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := &Runtime{ctx: ctx, waits: wait.NewHub()}
	found, managedAt, grantAt := false, -1, -1
	for i, s := range r.moduleStepLoop().Steps {
		switch s.Name {
		case "ingress-grants":
			found, grantAt = true, i
			if s.Drift == 0 || s.Drift > grantTableMaxAge/3 {
				t.Fatalf("drift %s", s.Drift)
			}
		case "managed":
			managedAt = i
		}
	}
	if !found || grantAt > managedAt {
		t.Fatalf("grant step at %d, managed at %d", grantAt, managedAt)
	}
}

// The node that runs the listener of an entry reaches that entry's backends
// with no Placement: the app.yaml line's node is named by the committed goal,
// its owner key mapped to the node now (a goal keeps the owner key it was
// planned under). Under the node's current key only, and only while the slot
// and the entry are on.
func TestBackendGrantServesTheNodeThatRunsTheEntrysListener(t *testing.T) {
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
	reach := grantPlacement(grantTree(t, nil)) // no Placement at all
	reach.ownerNode = func(owner [32]byte) (string, bool) {
		if owner == gateway {
			return "vps-1", true
		}
		return "", false
	}
	table := buildGrantTable(reach, keys, p, self, grantNow)
	q := grantRequest{Schema: 1, Key: "ingress/hsim/web", Service: "web", Task: "web-1", Generation: 7}
	if to, ok := table.allows("vps-1", vpsKey, q, grantNow); !ok || to.String() != "10.1.0.5:8080" {
		t.Fatalf("the node that runs the listener was refused: %v %v", to, ok)
	}
	if _, ok := table.allows("vps-1", sfcp.Identity{7}, q, grantNow); ok {
		t.Fatal("another key was allowed")
	}
	if _, ok := table.allows("jay3", vpsKey, q, grantNow); ok {
		t.Fatal("another node was allowed")
	}
	// without the owner mapping, or with the line gone, there is no way in
	if _, ok := buildGrantTable(grantPlacement(grantTree(t, nil)), keys, p, self, grantNow).allows("vps-1", vpsKey, q, grantNow); ok {
		t.Fatal("a goal's owner with no mapping and no Placement was allowed")
	}
	gone := grantPlacement(tree.Tree{})
	gone.ownerNode = reach.ownerNode
	if _, ok := buildGrantTable(gone, keys, p, self, grantNow).allows("vps-1", vpsKey, q, grantNow); ok {
		t.Fatal("the line is gone and the node was still allowed")
	}
}

// Every refusal names its reason, so the log can say why a gateway got 503.
func TestBackendGrantRefusalsNameTheirReason(t *testing.T) {
	self, other := [32]byte{1}, [32]byte{2}
	placed := grantPlacement(grantTree(t, []tree.Place{{Node: "vps-1"}}))
	table := buildGrantTable(placed, keys, grantProjection(self, other, false), self, grantNow)
	q := grantRequest{Schema: 1, Key: "ingress/hsim/web", Service: "web", Task: "web-1", Generation: 7}
	if _, why := table.decide("vps-1", vpsKey, q, grantNow); why != "" {
		t.Fatalf("placed gateway refused: %s", why)
	}
	for want, call := range map[string]func() string{
		"older than":                   func() string { _, w := table.decide("vps-1", vpsKey, q, grantNow.Add(time.Hour)); return w },
		"not a live backend":           func() string { c := q; c.Generation = 1; _, w := table.decide("vps-1", vpsKey, c, grantNow); return w },
		"not placed":                   func() string { _, w := table.decide("jay3", vpsKey, q, grantNow); return w },
		"not the node's committed key": func() string { _, w := table.decide("vps-1", sfcp.Identity{8}, q, grantNow); return w },
	} {
		if got := call(); !strings.Contains(got, want) {
			t.Fatalf("reason %q does not say %q", got, want)
		}
	}
}

// everyPort grants every seat: the tests that are not about port grants.
type everyPort struct{}

func (everyPort) Allows(string, string, uint16) bool { return true }
func (everyPort) Checked(string, string) string      { return "" }

func grantPlacement(t tree.Tree) grantReach { return grantPlacementFor(t, everyPort{}) }

// A peer's contact wakes the grant step: the member features the table depends
// on are learned from it.
func TestPeerContactWakesGrantStep(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := &Runtime{ctx: ctx, waits: wait.NewHub()}
	var on []wait.Source
	for _, s := range r.moduleStepLoop().Steps {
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
