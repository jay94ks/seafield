// SPDX-License-Identifier: Apache-2.0

package network

import (
	"net/netip"
	"strings"
	"testing"
)

// RestoreDetail says which entry a journal fails on, while Restore's own
// error stays the bare sentinel a committed result may keep.
func TestRestoreDetailNamesTheEntry(t *testing.T) {
	j := Journal{Schema: 1, Capacity: 16, Allocations: []Allocation{{Endpoint: "workload/task/b5b/b3/s", Owner: "o", Pool: "gone", Generation: 1, Address: netip.MustParseAddr("198.19.53.2")}}}
	if _, err := Restore(j); err != ErrPolicy {
		t.Fatalf("Restore error %v, want the bare ErrPolicy", err)
	}
	if detail := RestoreDetail(j); !strings.Contains(detail, "workload/task/b5b/b3/s") || !strings.Contains(detail, "pool gone") {
		t.Fatalf("detail %q", detail)
	}
	if detail := RestoreDetail(Journal{Schema: 1, Capacity: 16}); detail != "" {
		t.Fatalf("empty journal detail %q", detail)
	}
}
