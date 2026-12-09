// SPDX-License-Identifier: Apache-2.0

package control

import (
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/containerops"
)

// A refused permit says which part of the target moved since the plan, so
// the leader's log tells a restarted container from a redeployed Task.
func TestTargetDiffNamesWhatMoved(t *testing.T) {
	planned := containerops.Target{Tenant: "b5a", App: "a1", Service: "s", Node: "09f4a1234137bfd7", Instance: "workload/task/b5a/a1/s", Generation: 2, Revision: 5, NativeID: "abc", StartedAt: "2026-12-07T14:27:30Z"}
	if got := targetDiff(planned, planned); got != "no field differs" {
		t.Fatal(got)
	}
	now := planned
	now.Revision, now.StartedAt = 6, ""
	got := targetDiff(planned, now)
	if !strings.Contains(got, "revision 5→6") || !strings.Contains(got, "started 2026-12-07T14:27:30Z→") || strings.Contains(got, "native") {
		t.Fatal(got)
	}
}
