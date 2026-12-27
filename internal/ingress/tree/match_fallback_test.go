// SPDX-License-Identifier: Apache-2.0

package tree

import "testing"

func fallbackTree(t *testing.T) (Tree, map[string]string) {
	t.Helper()
	tr := Tree{Points: map[string]Point{}, Slots: map[string]Slot{}}
	d := Address{Host: "shop.example.com"}
	tr.Points[PointID(PointHost, d)] = Point{ID: PointID(PointHost, d), Kind: PointHost, Address: d, Domain: true}
	return tr, map[string]string{}
}

func matchSlot(v *View, path string) (Match, bool) {
	m := v.Match("shop.example.com", 443, path)
	return m, m.Slot != ""
}

// A request that ends at an automatic middle path step with no matching
// child goes to the nearest `*` above it: the slot's own node ends the chain
// and the rest is the path below that node.
func TestMiddleStepFallsBackToTheWildcardAbove(t *testing.T) {
	tr, ids := fallbackTree(t)
	ids["server"] = put(t, tr, "shop.example.com/p_v1", "server")
	ids["state"] = put(t, tr, "shop.example.com/p_v1/realtime/state", "state")
	put(t, tr, "shop.example.com/p_v1/realtime/stream", "stream")
	ids["web"] = put(t, tr, "shop.example.com/*", "web")
	v := Build(tr)
	// /p_v1/realtime is an automatic middle step with no child for "hb": the
	// request goes to the nearest `*` above it, the one of /p_v1 (a slot at a
	// path that has slots below it is that path's `*`).
	m := v.Match("shop.example.com", 443, "/p_v1/realtime/hb/create")
	if m.Slot != ids["server"] || m.Rest != "/realtime/hb/create" {
		t.Fatalf("got slot %q rest %q, want the p_v1 slot with the path below it", m.Slot, m.Rest)
	}
	// It is the match /p_v1/other would have given: same slot, same chain.
	direct := v.Match("shop.example.com", 443, "/p_v1/other")
	if direct.Slot != m.Slot || len(direct.Chain) != len(m.Chain) || direct.Chain[len(direct.Chain)-1] != m.Chain[len(m.Chain)-1] {
		t.Fatalf("chain %v differs from a direct match %v", m.Chain, direct.Chain)
	}
	// Named slots still win, the exact middle step too.
	if m := v.Match("shop.example.com", 443, "/p_v1/realtime/state"); m.Slot != ids["state"] {
		t.Fatalf("a named slot lost: %q", m.Slot)
	}
}

// With no `*` anywhere above, the request is still a 404.
func TestMiddleStepWithNoWildcardAboveIs404(t *testing.T) {
	tr, _ := fallbackTree(t)
	put(t, tr, "shop.example.com/api/v1", "v1")
	put(t, tr, "shop.example.com/api/v2", "v2")
	v := Build(tr)
	if m, ok := matchSlot(v, "/api"); ok {
		t.Fatalf("/api matched %q with no wildcard", m.Slot)
	}
}

// A step pinned by an admin keeps answering 404, and the search never passes
// above a Point.
func TestPinnedStepAndPointsStopTheFallback(t *testing.T) {
	tr, ids := fallbackTree(t)
	ids["web"] = put(t, tr, "shop.example.com/*", "web")
	put(t, tr, "shop.example.com/api/v1", "v1")
	put(t, tr, "shop.example.com/api/v2", "v2")
	a := addr(t, "shop.example.com/api")
	tr.Points[PointID(PointPath, a)] = Point{ID: PointID(PointPath, a), Kind: PointPath, Address: a, Pinned: true}
	v := Build(tr)
	if m, ok := matchSlot(v, "/api"); ok {
		t.Fatalf("a pinned step fell back to %q", m.Slot)
	}
	// An unpinned sibling branch still falls back.
	put(t, tr, "shop.example.com/docs/a", "a")
	put(t, tr, "shop.example.com/docs/b", "b")
	v = Build(tr)
	if m, _ := matchSlot(v, "/docs"); m.Slot != ids["web"] {
		t.Fatalf("an automatic step got %q", m.Slot)
	}
}

// A step delegated to another tenant answers 404 as well.
func TestDelegatedStepAnswers404(t *testing.T) {
	tr, ids := fallbackTree(t)
	ids["web"] = put(t, tr, "shop.example.com/*", "web")
	put(t, tr, "shop.example.com/team/a", "a")
	put(t, tr, "shop.example.com/team/b", "b")
	a := addr(t, "shop.example.com/team")
	tr.Points[PointID(PointPath, a)] = Point{ID: PointID(PointPath, a), Kind: PointPath, Address: a, Owner: Owner{Kind: OwnerTenant, Tenant: "team"}}
	v := Build(tr)
	if m, ok := matchSlot(v, "/team"); ok {
		t.Fatalf("a delegated step fell back to %q", m.Slot)
	}
}

// A `*` that is off answers as off (it is the matched slot, with the chain of
// that node), never a `*` one level higher; two nested middle steps fall back
// to the nearest `*`.
func TestNearestWildcardAndOffParent(t *testing.T) {
	tr, ids := fallbackTree(t)
	ids["top"] = put(t, tr, "shop.example.com/*", "top")
	ids["mid"] = put(t, tr, "shop.example.com/a/*", "mid")
	put(t, tr, "shop.example.com/a/b/c/d", "d")
	put(t, tr, "shop.example.com/a/b/c/e", "e")
	v := Build(tr)
	// /a/b/c is a middle step below /a/b below /a: the nearest `*` is /a/*.
	m, _ := matchSlot(v, "/a/b/c")
	if m.Slot != ids["mid"] || m.Rest != "/b/c" {
		t.Fatalf("got %q rest %q, want the nearest wildcard /a/*", m.Slot, m.Rest)
	}
	s := tr.Slots[ids["mid"]]
	s.Off = true
	tr.Slots[ids["mid"]] = s
	v = Build(tr)
	m, _ = matchSlot(v, "/a/b/c")
	if m.Slot != ids["mid"] || !v.tree.Slots[m.Slot].Off {
		t.Fatalf("an off wildcard did not answer as off: %q", m.Slot)
	}
}
