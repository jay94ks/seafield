// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"

	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// A row the listener dropped stays reachable by the listener node only if it
// was granted while listed and no entry of its service is shut.
func TestADroppedRowIsGrantedOnlyByItsOwnEarlierGrant(t *testing.T) {
	self, other := [32]byte{1}, [32]byte{2}
	entry := func(id, service string, off bool) tree.Entry {
		return tree.Entry{ID: id, Off: off, Target: tree.Target{Kind: tree.TargetApp, Tenant: "hsim", Name: "web", Service: service}}
	}
	reach := func(entries ...tree.Entry) grantReach {
		tr := grantTree(t, nil)
		for id, slot := range tr.Slots {
			slot.Entries = entries
			tr.Slots[id] = slot
		}
		r := grantPlacement(tr)
		r.ownerNode = func([32]byte) (string, bool) { return "vps-1", true }
		return r
	}
	p := grantProjection(self, other, false)
	rows := ownedBackends(p, self)
	empty := grantProjection(self, other, false)
	delete(empty.Goals, "ingress/hsim/web")
	q := grantRequest{Schema: 1, Key: "ingress/hsim/web", Service: "web", Task: "web-1", Generation: 7}
	on := buildGrantTable(reach(entry("web", "web", false), entry("api", "api", false)), keys, p, self, grantNow)
	if _, ok := on.allows("vps-1", vpsKey, q, grantNow); !ok {
		t.Fatal("the listed row is refused")
	}
	held := func(r grantReach, granted map[rowKey]grantKind) *grantTable {
		return buildGrantTable(r, keys, empty, self, grantNow, heldRows{rows, granted})
	}
	dropped := reach(entry("api", "api", false))
	first := held(dropped, on.listed)
	if _, ok := first.allows("vps-1", vpsKey, q, grantNow); !ok {
		t.Fatal("a granted row is refused once dropped")
	}
	if _, ok := held(dropped, first.listed).allows("vps-1", vpsKey, q, grantNow); !ok {
		t.Fatal("the grant is not remembered over a second table")
	}
	for name, table := range map[string]*grantTable{
		"never granted":            held(dropped, nil),
		"service entry off":        held(reach(entry("web", "web", true), entry("api", "api", false)), on.listed),
		"no entry of the app on":   held(reach(), on.listed),
		"whole app entry switched": held(reach(entry("all", "", true), entry("api", "api", false)), on.listed),
	} {
		if _, ok := table.allows("vps-1", vpsKey, q, grantNow); ok {
			t.Error(name, "is granted")
		}
	}
}

// Revoking a seat's port grant shuts the seat's entry, so its dropped row is
// refused at the next table.
func TestARevokedPortGrantShutsTheSeatEntry(t *testing.T) {
	a := tree.Address{Proto: "tcp", Node: "vps-1", Ports: []uint16{5432}}
	id := tree.SlotID(a, false, "")
	tr := tree.Tree{Points: map[string]tree.Point{}, Slots: map[string]tree.Slot{id: {
		ID: id, Address: a, Kind: tree.SlotBalance, Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: "hsim"},
		Entries: []tree.Entry{{ID: "db", Target: tree.Target{Kind: tree.TargetApp, Tenant: "hsim", Name: "db", Service: "pg"}}},
	}}}
	key := entryKey("hsim", "db", "pg")
	if r := grantPlacementFor(tr, portSet{"hsim/vps-1/5432": true}); r.shut[key] {
		t.Fatal("the granted seat is shut")
	}
	if r := grantPlacementFor(tr, portSet{}); !r.shut[key] {
		t.Fatal("the revoked seat is not shut")
	}
}

// The listener node reaches the rows it lists while an entry is switched off,
// so a deploy can check them. Nothing else that shuts an entry opens: a lost
// permit, a revoked port grant, a listener node with its gateways off, or a
// node that is only placed for the entry.
func TestSwitchedOffEntryKeepsOnlyTheListenersCheck(t *testing.T) {
	self, other := [32]byte{1}, [32]byte{2}
	vpsKey, _ := keys("vps-1")
	p := grantProjection(self, other, false)
	q := grantRequest{Schema: 1, Key: "ingress/hsim/web", Service: "web", Task: "web-1", Generation: 7}
	k := entryKey("hsim", "web", "web")
	reach := func(set func(*grantReach)) grantReach {
		r := grantReach{placed: map[string]map[string]bool{}, active: map[string]bool{}, activeL4: map[string]bool{}, shut: map[string]bool{k: true}, switchedOff: map[string]bool{k: true}}
		r.ownerNode = func([32]byte) (string, bool) { return "vps-1", true }
		set(&r)
		return r
	}
	allows := func(r grantReach, node string) bool {
		key, _ := keys(node)
		_, ok := buildGrantTable(r, keys, p, self, grantNow).allows(node, key, q, grantNow)
		return ok
	}
	if !allows(reach(func(*grantReach) {}), "vps-1") {
		t.Fatal("the listener node is refused while the entry is off")
	}
	if _, ok := buildGrantTable(reach(func(*grantReach) {}), keys, p, self, grantNow).allows("vps-1", vpsKey, q, grantNow); !ok {
		t.Fatal("refused")
	}
	for name, r := range map[string]grantReach{
		"shut by a lost permit or revoked port grant": reach(func(r *grantReach) { r.switchedOff = map[string]bool{} }),
		"gateways off": reach(func(r *grantReach) { r.roleOff = func(string) bool { return true } }),
		"no listener":  reach(func(r *grantReach) { r.ownerNode = nil }),
	} {
		if allows(r, "vps-1") {
			t.Error(name, "is granted")
		}
	}
	if allows(reach(func(r *grantReach) { r.placed[k] = map[string]bool{"vps-2": true} }), "vps-2") {
		t.Error("a placed node that does not run the listener is granted")
	}
}

// Only a switch counts as switched off: a port grant revoked on a switched-off
// seat leaves it shut.
func TestRevokedSeatIsNotSwitchedOff(t *testing.T) {
	a := tree.Address{Proto: "tcp", Node: "vps-1", Ports: []uint16{5432}}
	id := tree.SlotID(a, false, "")
	tr := tree.Tree{Points: map[string]tree.Point{}, Slots: map[string]tree.Slot{id: {
		ID: id, Address: a, Kind: tree.SlotBalance, Off: true, Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: "hsim"},
		Entries: []tree.Entry{{ID: "db", Target: tree.Target{Kind: tree.TargetApp, Tenant: "hsim", Name: "db", Service: "pg"}}},
	}}}
	key := entryKey("hsim", "db", "pg")
	if r := grantPlacementFor(tr, portSet{"hsim/vps-1/5432": true}); !r.shut[key] || !r.switchedOff[key] {
		t.Fatal("a switched-off seat is not marked")
	}
	if r := grantPlacementFor(tr, portSet{}); !r.shut[key] || r.switchedOff[key] {
		t.Fatal("a revoked seat counts as only switched off")
	}
}

// A slot that lost its place (the host's owner changed) is shut and does not
// count as switched off; the same slot with its place, switched off, does.
func TestLostPermitIsNotSwitchedOff(t *testing.T) {
	key := entryKey("hsim", "web", "")
	build := func(lose bool) grantReach {
		tr := grantTree(t, nil)
		for id, s := range tr.Slots {
			s.Off = true
			tr.Slots[id] = s
		}
		if lose {
			for id, p := range tr.Points {
				p.Owner.Tenant = "other"
				tr.Points[id] = p
			}
		}
		return grantPlacement(tr)
	}
	if r := build(false); !r.shut[key] || !r.switchedOff[key] {
		t.Fatal("a switched-off slot is not marked")
	}
	if r := build(true); !r.shut[key] || r.switchedOff[key] {
		t.Fatal("a slot without its permit counts as only switched off")
	}
}
