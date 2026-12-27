// SPDX-License-Identifier: Apache-2.0

package app

import (
	"encoding/hex"
	"testing"

	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/permit"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// A placed node that is not the goal's owner serves it through a grant; the
// owner of the goal keeps the normal path and gets no grant instance, and a
// node the Placement does not name gets none either.
func TestGrantInstancesOnlyForAPlacedNonOwner(t *testing.T) {
	owner, other := [32]byte{1}, [32]byte{2}
	apps := grantPlacement(grantTree(t, []tree.Place{{Node: "vps-1"}, {Node: "jay1"}})).byApp()
	p := grantProjection(owner, other, false)
	if got := grantGoals(apps, p, "vps-1", [32]byte{9}); !got["ingress/hsim/web"] || len(got) != 1 {
		t.Fatalf("placed non-owner: %v", got)
	}
	// the goal's owner is the node itself: normal path, no grant instance
	g := p.Goals["ingress/hsim/web"]
	g.Goal.Owner = [32]byte{9}
	p.Goals["ingress/hsim/web"] = g
	if got := grantGoals(apps, p, "vps-1", [32]byte{9}); len(got) != 0 {
		t.Fatalf("goal owner got a grant instance: %v", got)
	}
	if got := grantGoals(apps, p, "jay3", [32]byte{9}); len(got) != 0 {
		t.Fatalf("node outside the Placement: %v", got)
	}
	if got := grantGoals(nil, p, "vps-1", [32]byte{9}); len(got) != 0 {
		t.Fatalf("no Placement: %v", got)
	}
}

// The backend a placed gateway is told has no address and names its owner and
// what the request carries; the real backend is untouched.
func TestGrantedBackendCarriesNoAddress(t *testing.T) {
	self, other := [32]byte{1}, [32]byte{2}
	p := grantProjection(self, other, false)
	var o ownedBackend
	for _, b := range ownedBackends(p, self) {
		o = b
	}
	g := grantedBackend(o, self)
	if g.Address.IsValid() || g.Grant == nil || g.Grant.Owner != hex.EncodeToString(self[:]) || g.Grant.Key != o.Key || g.Grant.Service != o.Service || g.Port != o.Backend.Port {
		t.Fatalf("granted backend: %+v", g)
	}
	if !o.Backend.Address.IsValid() || o.Backend.Grant != nil {
		t.Fatalf("the owner's backend changed: %+v", o.Backend)
	}
}

// Reports go to every node the table names for the app, in a stable order,
// and to none when there is no table (feature off).
func TestGrantGatewaysListsPlacedNodeKeys(t *testing.T) {
	var none *grantTable
	if got := none.gateways("hsim", "web"); got != nil {
		t.Fatal(got)
	}
	table := &grantTable{placed: permit.Holders[sfcp.Identity]{entryKey("hsim", "web", ""): {"b": {2}, "a": {1}}}}
	got := table.gateways("hsim", "web")
	if len(got) != 2 || got[0] != [32]byte{1} || got[1] != [32]byte{2} {
		t.Fatalf("gateways: %v", got)
	}
	if table.gateways("hsim", "other") != nil {
		t.Fatal("another app's gateways")
	}
	_ = ingress.BackendSpec{}
}

// The grant instance's key is the same on every restart for the same kept
// instances, and a retired instance's key is never reused.
func TestGrantInstanceKeyIsDeterministic(t *testing.T) {
	first := grantKeyAfter(nil, "ingress/hsim/web", 7)
	if first != "grant/ingress/hsim/web#7.0" || grantKeyAfter(nil, "ingress/hsim/web", 7) != first {
		t.Fatalf("first key %q", first)
	}
	next := grantKeyAfter([]string{first, "grant/ingress/hsim/other#7.0", "ingress/hsim/web"}, "ingress/hsim/web", 7)
	if next != "grant/ingress/hsim/web#7.1" {
		t.Fatalf("next key %q", next)
	}
}
