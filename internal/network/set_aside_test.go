// SPDX-License-Identifier: Apache-2.0

package network

import (
	"net/netip"
	"testing"
)

func TestSetAsideKeepsTheAddressUntilReleased(t *testing.T) {
	b, _ := NewBook(8)
	b, err := b.AddPool(Pool{ID: "p", Network: "n", Owner: "o", Prefix: netip.MustParsePrefix("10.0.0.0/29"), Gateway: netip.MustParseAddr("10.0.0.1"), MTU: 1280})
	if err != nil {
		t.Fatal(err)
	}
	var first, second Allocation
	if b, first, err = b.Reserve("a", "o", "n", "p", 1, netip.Addr{}); err != nil {
		t.Fatal(err)
	}
	if b, second, err = b.Reserve("a", "o", "n", "p", 2, netip.Addr{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err = b.Reserve("a", "o", "n", "p", 3, netip.Addr{}); err == nil {
		t.Fatal("a third generation without setting one aside")
	}
	if b, err = b.SetAside("a", 2); err != nil {
		t.Fatal(err)
	}
	var third Allocation
	if b, third, err = b.Reserve("a", "o", "n", "p", 3, netip.Addr{}); err != nil {
		t.Fatal(err)
	}
	if third.Address == first.Address || third.Address == second.Address {
		t.Fatal("the new generation got a held address", third.Address)
	}
	if got, ok := b.AllocationOf("a", 2); !ok || got != second {
		t.Fatal("the set aside generation is not found", got, ok)
	}
	if older, ok := b.Older("a", 3); !ok || older != first {
		t.Fatal("the original is the older one", older, ok)
	}
	if got, ok := b.AllocationAt(second.Address); !ok || got != second || b.Count() != 3 {
		t.Fatal("the set aside address is not taken", got, b.Count())
	}
	if _, err = b.SetAside("a", 1); err == nil {
		t.Fatal("a second one set aside")
	}
	// Another endpoint fills the pool without getting the held address.
	for i := 0; ; i++ {
		next, got, err := b.Reserve("x"+string(rune('a'+i)), "o", "n", "p", 1, netip.Addr{})
		if err != nil {
			break
		}
		if got.Address == second.Address {
			t.Fatal("the set aside address was given out")
		}
		b = next
	}
	restored, err := Restore(b.Checkpoint())
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := restored.AllocationOf("a", 2); !ok || got != second || restored.Count() != b.Count() {
		t.Fatal("the checkpoint lost the set aside one", got, ok)
	}
	if b, err = restored.Release(second); err != nil {
		t.Fatal(err)
	}
	if len(b.Checkpoint().Left) != 0 {
		t.Fatal("left over", b.Checkpoint().Left)
	}
	if got, ok := b.AllocationOf("a", 1); !ok || got != first {
		t.Fatal("the original went with it", got, ok)
	}
}
