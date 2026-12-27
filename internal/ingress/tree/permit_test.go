// SPDX-License-Identifier: Apache-2.0

package tree

import "testing"

// Every slot Apply accepts is permitted right after it, for every kind of
// actor and every kind of place owner: admission and Permitted share one
// rule, so a working service (a delegated host included) never stops.
func TestPermittedMatchesAdmission(t *testing.T) {
	owners := map[string]Owner{
		"tenant":  {Kind: OwnerTenant, Tenant: "team"},
		"app":     {Kind: OwnerApp, Tenant: "team", App: "shop"},
		"cluster": {Kind: OwnerCluster},
		"foreign": {Kind: OwnerTenant, Tenant: "elsewhere"},
	}
	actors := map[string]Actor{"admin": admin, "team": team, "shop": shop, "other": other, "system": system}
	accepted := 0
	for on, o := range owners {
		for an, a := range actors {
			tr := must(t, Tree{}, admin, Op{Op: OpDomainAdd, Address: "example.com", Value: val(t, DomainValue{Owner: o})})
			r, err := Apply(tr, a, []Op{{Op: OpSlotAdd, Address: "shop.example.com/api", Value: val(t, lb("shop"))}}, 2)
			if err != nil {
				continue
			}
			accepted++
			v := Build(r.Tree)
			for id := range r.Tree.Slots {
				if ok, why := v.Permitted(id); !ok {
					t.Errorf("place %s, actor %s: accepted but not permitted: %s", on, an, why)
				}
			}
		}
	}
	if accepted < 6 {
		t.Fatalf("only %d writes accepted; the matrix lost its meaning", accepted)
	}
}

// An admin taking the host back stops the tenant's slot: it answers like an
// unknown path (no shorter prefix, no wildcard), the app is untouched, and
// giving the host back serves it again.
func TestPermitEndsWhenTheHostIsTakenBack(t *testing.T) {
	tr := base(t)
	tr = must(t, tr, team,
		Op{Op: OpSlotAdd, Address: "shop.example.com/api", Value: val(t, lb("api"))},
		Op{Op: OpSlotAdd, Address: "shop.example.com/", Value: val(t, lb("root"))})
	serves := func(tr Tree, path string) string { return Build(tr).Match("shop.example.com", 443, path).Slot }
	if serves(tr, "/api/x") == "" {
		t.Fatal("not served while owned")
	}
	// the slot under a more specific host point goes to the cluster
	taken := must(t, tr, admin,
		Op{Op: OpDelegate, Address: "shop.example.com", Value: val(t, DelegateValue{Kind: PointHost, Owner: Owner{Kind: OwnerCluster}})})
	v := Build(taken)
	if len(v.Unpermitted()) != 2 {
		t.Fatalf("unpermitted %v", v.Unpermitted())
	}
	for _, p := range []string{"/api/x", "/other"} {
		if got := serves(taken, p); got != "" {
			t.Fatalf("%s still served by %s after the host was taken back", p, got)
		}
	}
	for _, why := range v.Unpermitted() {
		if why != PermitNotOwner {
			t.Fatalf("reason %q", why)
		}
	}
	back := must(t, taken, admin,
		Op{Op: OpDelegate, Address: "shop.example.com", Value: val(t, DelegateValue{Kind: PointHost, Owner: Owner{Kind: OwnerTenant, Tenant: "team"}})})
	if serves(back, "/api/x") == "" {
		t.Fatal("not served after the host came back")
	}
}

// A slot of the admin stands as long as a place exists; a slot with no place
// or under a pending host does not.
func TestSlotPermitCases(t *testing.T) {
	pts := map[string]Point{
		PointID(PointHost, Address{Host: "example.com"}): {Kind: PointHost, Address: Address{Host: "example.com"}, Domain: true, Owner: Owner{Kind: OwnerCluster}},
	}
	cluster := Slot{Address: Address{Host: "a.example.com", Path: "/"}, Owner: Owner{Kind: OwnerCluster}}
	if ok, why := SlotPermit(pts, cluster); !ok {
		t.Fatalf("admin slot: %s", why)
	}
	if ok, why := SlotPermit(pts, Slot{Address: Address{Host: "a.example.com", Path: "/"}, Owner: Owner{Kind: OwnerTenant, Tenant: "team"}}); ok || why != PermitNotOwner {
		t.Fatalf("tenant slot on cluster place: %v %q", ok, why)
	}
	if ok, why := SlotPermit(pts, Slot{Address: Address{Host: "a.other.org", Path: "/"}, Owner: Owner{Kind: OwnerCluster}}); ok || why != PermitNoDomain {
		t.Fatalf("no domain: %v %q", ok, why)
	}
	pend := Point{Kind: PointHost, Address: Address{Host: "a.example.com"}, Owner: Owner{Kind: OwnerTenant, Tenant: "team"}, Pending: true}
	pts[PointID(PointHost, pend.Address)] = pend
	if ok, why := SlotPermit(pts, Slot{Address: Address{Host: "a.example.com", Path: "/"}, Owner: Owner{Kind: OwnerTenant, Tenant: "team"}}); ok || why != PermitPending {
		t.Fatalf("pending: %v %q", ok, why)
	}
}

// Removing or clearing records never leaves a slot without its place, and
// never silently takes a delegation away: a host delegated to a tenant keeps
// its owner when its placement is set and cleared again.
func TestClearingAPlacementKeepsTheDelegationAndTheSlotPermit(t *testing.T) {
	tr := must(t, Tree{}, admin, Op{Op: OpDomainAdd, Address: "corp.com"})
	tr = must(t, tr, admin, Op{Op: OpDelegate, Address: "shop.corp.com", Value: val(t, DelegateValue{Kind: PointHost, Owner: Owner{Kind: OwnerTenant, Tenant: "team"}})})
	tr = must(t, tr, team, Op{Op: OpSlotAdd, Address: "shop.corp.com/", Value: val(t, lb("x"))})
	tr = must(t, tr, admin, Op{Op: OpPlacementSet, Address: "shop.corp.com", Value: val(t, PlacementValue{Kind: PointHost, Placement: []Place{{Node: "n1"}}})})
	tr = must(t, tr, admin, Op{Op: OpPlacementSet, Address: "shop.corp.com", Value: val(t, PlacementValue{Kind: PointHost})})
	if u := Build(tr).Unpermitted(); len(u) != 0 {
		t.Fatalf("clearing the placement stopped slots: %v", u)
	}
}

// Removing a domain is refused while slots remain under it, and a rejected
// request cannot strand a slot (a pending host takes no slot).
func TestDomainRemovalAndRejectionNeverStrandASlot(t *testing.T) {
	tr := base(t)
	tr = must(t, tr, team, Op{Op: OpSlotAdd, Address: "shop.example.com/", Value: val(t, lb("x"))})
	refused(t, tr, admin, CodeSlotInUse, Op{Op: OpDomainRemove, Address: "example.com"})
	pend := must(t, Tree{}, admin, Op{Op: OpDomainAdd, Address: "corp.com"})
	asker := team
	asker.User, asker.At = "kim", 1
	pend = must(t, pend, asker, Op{Op: OpDomainRequest, Address: "shop.corp.com"})
	refused(t, pend, team, CodeNotOwner, Op{Op: OpSlotAdd, Address: "shop.corp.com/", Value: val(t, lb("x"))})
	pend = must(t, pend, admin, Op{Op: OpDomainReject, Address: "shop.corp.com"})
	if len(Build(pend).Unpermitted()) != 0 || len(pend.Slots) != 0 {
		t.Fatal("a rejected request left a slot")
	}
}

// A slot that lost its permit answers like an unknown path of a known host:
// the port stays, so the host's certificate and its other slots are not cut
// off with it.
func TestAnUnpermittedSlotLeavesTheRestOfTheHostServing(t *testing.T) {
	tr := base(t)
	tr = must(t, tr, team,
		Op{Op: OpSlotAdd, Address: "shop.example.com/", Value: val(t, lb("root"))},
		Op{Op: OpSlotAdd, Address: "shop.example.com/api", Value: val(t, lb("api"))})
	tr = must(t, tr, admin,
		Op{Op: OpDelegate, Address: "shop.example.com", Value: val(t, DelegateValue{Kind: PointHost, Owner: Owner{Kind: OwnerCluster}})})
	// The cluster itself keeps /api: its slot needs only a place.
	for id, s := range tr.Slots {
		if s.Address.Path == "/api" {
			s.Owner = Owner{Kind: OwnerCluster}
			tr.Slots[id] = s
		}
	}
	v := Build(tr)
	root := v.Match("shop.example.com", 443, "/")
	if root.Slot != "" {
		t.Fatalf("the unpermitted / is served by %s", root.Slot)
	}
	known := v.Match("shop.example.com", 443, "/nothing-here")
	if root.Port != known.Port || root.Port == "" {
		t.Fatalf("the unpermitted slot answers port %q, an unknown path of the host %q", root.Port, known.Port)
	}
	if v.Match("shop.example.com", 443, "/api/x").Slot == "" {
		t.Fatal("the permitted /api is cut off with the host")
	}
}
