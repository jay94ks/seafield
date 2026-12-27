// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"testing"

	"github.com/jay94ks/seafield/internal/network/services"
)

// The policy is read once per state: a Raft position that moved without the
// state does not interpret the catalog again.
func TestDNSPolicyIsReadOncePerState(t *testing.T) {
	var c dnsPolicyCache
	reads := 0
	resolve := func() (services.DNSOwnerPolicy, error) { reads++; return services.DNSOwnerPolicy{}, nil }
	view := dnsPolicyView{index: 5, epoch: 1, raftIndex: 10, term: 1}
	for _, at := range []uint64{10, 11, 12, 10} {
		view.raftIndex = at
		if _, err := c.current(context.Background(), view, dnsPolicyName{"t", "dns"}, resolve); err != nil {
			t.Fatal(err)
		}
	}
	if reads != 1 {
		t.Fatal("reads of one state:", reads)
	}
	view.index, view.raftIndex = 6, 13
	if _, err := c.current(context.Background(), view, dnsPolicyName{"t", "dns"}, resolve); err != nil || reads != 2 {
		t.Fatal("a new state is not read:", reads, err)
	}
}
