// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"testing"
)

// detachFixture deploys web attached to the extra network, then redeploys
// it without that attachment (attachFixture the other way round).
func detachFixture(t *testing.T) *inventoryFixture {
	t.Helper()
	return redeployedFixtureIn(t, func(f *fixture, input *Compose, ctx *PlanningContext) {
		attachSetup(t, f, input, ctx, false)
		web := input.Services["web"]
		web.Networks["extra"] = Attachment{}
		input.Services["web"] = web
	}, func(input *Compose) {
		web := input.Services["web"]
		delete(web.Networks, "extra")
		input.Services["web"] = web
	}, nil)
}

// Z1: detaching a network keeps the web container: its Task mutates under
// the same generation; only the detached network's own steps retire.
func TestNetworkDetachRedeployUpdatesTasksInPlace(t *testing.T) {
	x := detachFixture(t)
	before := map[string]Claim{}
	for _, c := range x.a.Claims() {
		before[c.Step.Key] = c
	}
	changes, err := x.a.Changes(x.b, false)
	if err != nil {
		t.Fatal(err)
	}
	updated := map[string]bool{}
	for _, c := range changes {
		switch {
		case c.Action == "RuntimeUpdate" && before[c.Key].Step.Kind == "task":
			updated[c.Key] = true
		case c.Action == "Replace":
			t.Fatal("network detach replaced", c.Key, c.Action, c.Reason)
		}
	}
	if len(updated) != 1 {
		t.Fatalf("%d Tasks updated in place, want 1: %+v", len(updated), changes)
	}
	if x.e.d.Replacement != nil {
		t.Fatal("network detach planned a replacement")
	}
	if r, retiring := x.a.Retirement(); retiring {
		for _, target := range r.Targets {
			if target.Original.Step.Kind == "task" {
				t.Fatal("network detach retires a Task", target.Original.Step.Key)
			}
		}
	}
	t.Logf("changes: %+v", changes)
}
