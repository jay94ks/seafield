// SPDX-License-Identifier: Apache-2.0

package app

import (
	"slices"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/observability"
)

func TestPurgeWaitsForTheSlowMember(t *testing.T) {
	now := uint64(time.Now().UnixMilli())
	report := func(node string, at, applied uint64) observability.Report {
		return observability.Report{Node: node, At: at, Consensus: &observability.Consensus{AppliedIndex: applied}}
	}
	members := []string{"a", "b", "c", "d", "e"}
	reports := []observability.Report{
		report("b", now, 120), report("c", now, 100), // c has not applied 120
		report("d", now-3_600_000, 5), // not fresh: down, never holds
		// e never reported (joining): never holds
	}
	if got := laggingMembers(members, reports, "a", 120, now); !slices.Equal(got, []string{"c"}) {
		t.Fatalf("waiting = %v, want [c]", got)
	}
	reports[1] = report("c", now, 121)
	if got := laggingMembers(members, reports, "a", 120, now); len(got) != 0 {
		t.Fatalf("waiting = %v after the slow member caught up", got)
	}
	// An older report of the same member does not hide a newer one.
	reports = append(reports, report("c", now-1000, 1))
	if got := laggingMembers(members, reports, "a", 120, now); len(got) != 0 {
		t.Fatalf("an older report held the purge: %v", got)
	}
}
