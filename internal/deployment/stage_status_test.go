// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

// The operator reads why a deploy is Failed from the stages: a sent step
// without a result is listed as open, a step whose command was refused is
// listed first with its code and reason.
func TestStageStatusesNameTheRefusedStep(t *testing.T) {
	x := runFixture(t)
	key := x.b.Steps()[0].Key
	if got := x.e.StageStatuses(8); len(got) != 0 {
		t.Fatal("nothing sent yet", got)
	}
	x.prepare(key)
	cmd := x.send(key)
	got := x.e.StageStatuses(8)
	if len(got) != 1 || got[0].Key != key || !got[0].Sent || got[0].ResultCode != nil {
		t.Fatal("a sent step without a result is open", got)
	}
	r := x.apply(cmd)
	r.Code, r.Reason, r.Revision, r.Generation = state.NotMet, "refused for the test", r.Index, r.Index
	x.save(x.e.Commit(x.e.Revision(), key, cmd, r))
	if x.e.Status() != "Failed" {
		t.Fatal("a refused step fails the deploy", x.e.Status())
	}
	got = x.e.StageStatuses(8)
	if len(got) != 1 || got[0].ResultCode == nil || *got[0].ResultCode != uint8(state.NotMet) || got[0].ResultReason != "refused for the test" {
		t.Fatal("the failing step is named with its code and reason", got)
	}
}
