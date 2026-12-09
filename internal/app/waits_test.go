// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/wait"
)

func TestInspectWaitsShowsSubscriptionsAndLoops(t *testing.T) {
	r := &Runtime{waits: wait.NewHub()}
	sub := r.waits.Watch("join", wait.On(wait.Books, "control/members"))
	defer sub.Close()
	r.waits.Notify(wait.Books, "control/members")
	r.addWaitLoop(&wait.Loop{Name: "modules"})
	got := r.inspectWaits("n1")
	if got.Node != "n1" || len(got.Subs) != 1 || got.Subs[0].Name != "join" || got.Subs[0].Wakes != 1 || !got.Subs[0].Pending || got.Subs[0].On[0] != "books:control/members" {
		t.Fatalf("%+v", got)
	}
	if len(got.Loops) != 1 || got.Loops[0].Name != "modules" {
		t.Fatalf("%+v", got.Loops)
	}
}

func TestPassWatchRecordsEachStage(t *testing.T) {
	var rec wait.Record
	w := newPassWatch(&rec, []string{"raft-index"})
	w.enter("certificates")
	w.enter("managed")
	w.fail(errors.New("boom"))
	w.done()
	steps, _ := rec.Status()
	if len(steps) != 2 || steps[0].Name != "certificates" || steps[0].Error != "" || steps[1].Error != "boom" || steps[1].Why[0] != "raft-index" {
		t.Fatalf("%+v", steps)
	}
}
