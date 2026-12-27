// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
)

func TestDNSAvailabilityIsBuiltOncePerTenantAndState(t *testing.T) {
	var c dnsPolicyCache
	built := 0
	get := func(view dnsPolicyView, tenant string) *control.DNSAvailability {
		t.Helper()
		a, err := c.availability(view, tenant, func() (*control.DNSAvailability, error) {
			built++
			return &control.DNSAvailability{}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	view := dnsPolicyView{index: 5, raftIndex: 5}
	first := get(view, "a")
	// A later Raft position of the same state shares it.
	if get(dnsPolicyView{index: 5, raftIndex: 9}, "a") != first || built != 1 {
		t.Fatal("same state built again", built)
	}
	get(view, "b")
	if built != 2 {
		t.Fatal("another tenant shared the evidence", built)
	}
	// A new state, such as a paused server, is read again.
	next := dnsPolicyView{index: 6, raftIndex: 10}
	if get(next, "a") == first || built != 3 {
		t.Fatal("the new state used the old evidence", built)
	}
	// A query still on the older view reads its own and keeps the newer one.
	get(view, "a")
	current := get(next, "a")
	if built != 4 || get(next, "a") != current {
		t.Fatal("an older view replaced the newer evidence", built)
	}
}
