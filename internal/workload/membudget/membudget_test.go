// SPDX-License-Identifier: Apache-2.0

package membudget

import "testing"

func TestDeriveRatios(t *testing.T) {
	const g = 1 << 30
	b := Derive(Host{RAM: 8 * g, Swap: 4 * g}, Overrides{})
	if b.Reserve != pct(8*g, 12) || b.RAM != 8*g-b.Reserve || b.Swap != 2*g {
		t.Fatal(b)
	}
	// A small host keeps the floor but never more than a quarter of RAM.
	if b := Derive(Host{RAM: 2 * g}, Overrides{}); b.Reserve != 384<<20 || b.Swap != 0 {
		t.Fatal(b)
	}
	if b := Derive(Host{RAM: 1 << 30 / 4}, Overrides{}); b.Reserve != 1<<30/16 {
		t.Fatal("reserve over a quarter of RAM", b)
	}
	// Huge hosts: 12% is under the ceiling.
	if b := Derive(Host{RAM: 64 * g}, Overrides{}); b.Reserve > 16*g {
		t.Fatal(b)
	}
}

func TestDeriveOverrides(t *testing.T) {
	const g = 1 << 30
	h := Host{RAM: 8 * g, Swap: 4 * g}
	b := Derive(h, Overrides{Reserve: g, RAM: 3 * g, Swap: 3 * g})
	if b.Reserve != g || b.RAM != 3*g || b.Swap != 3*g {
		t.Fatal(b)
	}
	// An override never grants more than the host has.
	b = Derive(h, Overrides{RAM: 100 * g, Swap: 100 * g})
	if b.RAM > 8*g || b.Swap != 4*g {
		t.Fatal(b)
	}
	// No swap on the host means none to budget.
	if b := Derive(Host{RAM: 8 * g}, Overrides{Swap: g}); b.Swap != 0 {
		t.Fatal(b)
	}
}

func TestFor(t *testing.T) {
	b := Budget{Swap: 1 << 30}
	s := For(4<<30, 0, b)
	if s.High != 4<<30-4<<30/8 || s.Swap != 1<<30 || s.SwapHigh != s.Swap-s.Swap/8 {
		t.Fatal(s)
	}
	// W is a quarter of the limit when the budget is larger.
	if s := For(1<<30, 0, b); s.Swap != 1<<28 {
		t.Fatal(s)
	}
	if (For(0, 0, b) != Soft{}) {
		t.Fatal("no limit has no soft limits")
	}
	if s := For(1<<30, 0, Budget{}); s.Swap != 0 || s.SwapHigh != 0 || s.High == 0 {
		t.Fatal(s)
	}
}

func TestMergeNodeAndQuota(t *testing.T) {
	const gib = 1 << 30
	h := Host{RAM: 8 * gib, Swap: 4 * gib}
	for _, c := range []struct {
		node, quota Overrides
		reserve     uint64
		swap        uint64
	}{
		{Overrides{}, Overrides{}, 0, 0},
		{Overrides{Reserve: 2 * gib, Swap: gib}, Overrides{}, 2 * gib, gib},
		{Overrides{Swap: 3 * gib}, Overrides{Swap: gib}, 0, gib}, // the quota caps
		{Overrides{Swap: gib}, Overrides{Swap: 3 * gib}, 0, gib}, // the node's smaller value stays
		{Overrides{}, Overrides{Swap: 2 * gib, RAM: 4 * gib}, 0, 2 * gib},
	} {
		o := Merge(c.node, c.quota)
		if o.Reserve != c.reserve || o.Swap != c.swap || o.RAM != c.quota.RAM {
			t.Errorf("Merge(%+v, %+v) = %+v", c.node, c.quota, o)
		}
		if b := Derive(h, o); c.reserve != 0 && b.Reserve != c.reserve {
			t.Errorf("reserve %d, want %d", b.Reserve, c.reserve)
		}
	}
}

// The swap allowance follows the reservation (the number the planner counts),
// memory.high the limit; no reservation, or one above the limit, is the limit.
func TestForReservation(t *testing.T) {
	b := Budget{Swap: 4 << 30}
	full := For(4<<30, 0, b)
	res := For(4<<30, 1<<30, b)
	if res.High != full.High {
		t.Fatalf("memory.high moved with the reservation: %d vs %d", res.High, full.High)
	}
	if res.Swap != Allowance(1<<30, b.Swap) || res.Swap >= full.Swap {
		t.Fatalf("swap %d is not the reservation's allowance %d", res.Swap, Allowance(1<<30, b.Swap))
	}
	if For(4<<30, 8<<30, b) != full {
		t.Fatal("a reservation above the limit is not the limit")
	}
}
