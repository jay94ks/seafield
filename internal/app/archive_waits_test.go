// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"

	"github.com/jay94ks/seafield/internal/observability"
)

// The waits are kept in memory, set again by every pass of a still waiting step,
// cleared when the step passes, bounded, and listed in a fixed order.
func TestArchiveWaitsSetClearAndBound(t *testing.T) {
	var w archiveWaits
	if w.list() != nil {
		t.Fatal("a node that waits on nothing lists something")
	}
	w.set("t2", "a-1", archiveKeyMissingCode)
	w.set("t1", "a-9", archiveKeyMissingCode)
	w.set("t1", "a-9", archiveKeyMissingCode)
	got := w.list()
	if len(got) != 2 || got[0].Tenant != "t1" || got[1].Tenant != "t2" || got[0].Code != archiveKeyMissingCode {
		t.Fatalf("list %+v", got)
	}
	w.set("t1", "a-9", "")
	if got := w.list(); len(got) != 1 || got[0].Tenant != "t2" {
		t.Fatalf("after the step passed: %+v", got)
	}
	var many archiveWaits
	for i := 0; i < observability.MaxArchiveWaits+5; i++ {
		many.set("t", "a-"+string(rune('a'+i%26))+string(rune('a'+i/26)), archiveKeyMissingCode)
	}
	if n := len(many.list()); n != observability.MaxArchiveWaits {
		t.Fatalf("%d waits kept", n)
	}
}
