// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"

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

// A goal marked ViaGrant is judged by the goal's owner key alone: this is the
// second branch. It does NOT end when the placement does, only when the goal
// is replanned. Pinned as it is today; the fold must not make revocation
// slower than the placed path (the placement stays a condition, AND).
func TestPinViaGrantGoalIsNotEndedByThePlacement(t *testing.T) {
	self, gateway := [32]byte{1}, [32]byte(vpsKey)
	p := grantProjection(self, [32]byte{2}, false)
	g := p.Goals["ingress/hsim/web"]
	g.Goal.Owner = gateway
	g.Ingress.ViaGrant = true
	p.Goals["ingress/hsim/web"] = g
	withPlacement := buildGrantTable(grantPlacement(grantTree(t, []tree.Place{{Node: "vps-1"}})), keys, p, self, grantNow)
	noPlacement := buildGrantTable(grantPlacement(grantTree(t, nil)), keys, p, self, grantNow)
	for name, tb := range map[string]*grantTable{"placed": withPlacement, "placement removed": noPlacement} {
		if _, ok := tb.allows("vps-1", vpsKey, gwReq, grantNow); !ok {
			t.Errorf("%s: the goal's owner was refused", name)
		}
	}
}

// After an identity rotation the node's committed key is a new one while the
// goal still names the key it was planned under. The via branch compares the
// raw owner; the placed branch the committed key. Pinned: a rotated gateway
// that is placed is allowed under its new key, one that is only ViaGrant is
// refused (until the goal is replanned).
func TestPinGatewayAfterIdentityRotation(t *testing.T) {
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

	placed := buildGrantTable(grantPlacement(grantTree(t, []tree.Place{{Node: "vps-1"}})), rotated, p, self, grantNow)
	if _, ok := placed.allows("vps-1", newKey, gwReq, grantNow); !ok {
		t.Error("a placed gateway under its new committed key was refused")
	}
	// Two defects of the via branch, pinned so the fold flips them on purpose:
	// the key the node no longer holds is still accepted through the goal's
	// raw owner, and a via-only gateway under its committed key is refused.
	if _, ok := placed.allows("vps-1", oldKey, gwReq, grantNow); !ok {
		t.Error("the old key is no longer allowed: the fold fixed the raw-owner defect, flip this pin")
	}
	viaOnly := buildGrantTable(nil, rotated, p, self, grantNow)
	if _, ok := viaOnly.allows("vps-1", newKey, gwReq, grantNow); ok {
		t.Error("a via-only gateway under its new key is allowed: the fold fixed the rotation defect, flip this pin")
	}
}
