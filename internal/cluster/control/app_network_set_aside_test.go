// SPDX-License-Identifier: Apache-2.0

package control

import (
	"net/netip"
	"testing"

	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/network/services"
)

// An instance that never held the address a takeover set aside still applies
// all three generations of the endpoint.
func TestSetAsideAllocationAppliesToANewInstance(t *testing.T) {
	book, err := network.NewBook(8)
	if err != nil {
		t.Fatal(err)
	}
	pool := network.Pool{ID: "p", Network: "n", Owner: "o", Prefix: netip.MustParsePrefix("10.0.0.0/29"), Gateway: netip.MustParseAddr("10.0.0.1"), MTU: 1280}
	empty, err := book.AddPool(pool)
	if err != nil {
		t.Fatal(err)
	}
	book = empty
	for _, generation := range []uint64{1, 2} {
		if book, _, err = book.Reserve("a", "o", "n", "p", generation, netip.Addr{}); err != nil {
			t.Fatal(err)
		}
	}
	if book, err = book.SetAside("a", 2); err != nil {
		t.Fatal(err)
	}
	if book, _, err = book.Reserve("a", "o", "n", "p", 3, netip.Addr{}); err != nil {
		t.Fatal(err)
	}
	fresh, err := services.NewAuthority([32]byte{1}, empty)
	if err != nil {
		t.Fatal(err)
	}
	pools := map[string]network.Pool{"p": pool}
	for range 2 {
		if fresh, err = applyStaticAllocations(fresh, book.Checkpoint(), pools); err != nil {
			t.Fatal(err)
		}
		for _, generation := range []uint64{1, 2, 3} {
			if _, held := fresh.AddressBook().AllocationOf("a", generation); !held {
				t.Fatal("generation not held", generation)
			}
		}
		if left := fresh.AddressBook().Checkpoint().Left; len(left) != 1 || left[0].Value != 2 {
			t.Fatal("set aside", left)
		}
	}
}
