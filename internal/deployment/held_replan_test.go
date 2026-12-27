// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"encoding/json"
	"maps"
	"strconv"
	"strings"
	"testing"
)

// heldAdd deploys tagCompose with a second service that gets an automatic
// address, held for web's tag, and returns that service's key and address
// and the planning inputs of the resolution.
func heldAdd(t *testing.T) (x *inventoryFixture, extra, address string, ctx PlanningContext) {
	t.Helper()
	x, web := tagFixture(t)
	c := tagCompose(t)
	s := c.Services["web"]
	added := s
	added.Image = "docker.io/library/nginx@sha256:" + strings.Repeat("e", 64)
	added.Ports, added.Volumes, added.DependsOn = nil, nil, nil
	added.Networks = map[string]Attachment{}
	for n := range s.Networks {
		added.Networks[n] = Attachment{}
	}
	c.Services["extra"] = added
	_, begin := x.current(c)
	for _, f := range []string{FeatureTaskSurge, FeatureTagReplan, FeatureTagHoldPlan} {
		begin.Features[f] = true
	}
	b, err := Compile(c, x.f.c, begin)
	if err != nil {
		t.Fatal(err)
	}
	x.keep(x.a.BeginDeploy(x.a.Revision(), x.f.c, begin, b, "redeploy", "submitter", 1, false))
	x.e, _ = x.a.Execution()
	if !x.e.TagHeld() {
		t.Fatal("not held")
	}
	extra = strings.TrimSuffix(web, "web") + "extra"
	address = taskAddress(t, x, extra)
	_, ctx = x.current(c)
	maps.Copy(ctx.Features, begin.Features)
	return x, extra, address, ctx
}

func taskAddress(t *testing.T, x *inventoryFixture, key string) string {
	t.Helper()
	for _, step := range x.e.d.Plan.Steps {
		if step.Key != key {
			continue
		}
		var service ComposeService
		if err := json.Unmarshal(step.Goal, &service); err != nil {
			t.Fatal(err)
		}
		for _, a := range service.Networks {
			return a.IPv4
		}
	}
	t.Fatal("no task", key)
	return ""
}

// take records address as another app's.
func take(ctx *PlanningContext, address string) {
	taken := maps.Clone(ctx.Addresses)
	if taken == nil {
		taken = map[string]ObjectRef{}
	}
	taken[address] = ObjectRef{Key: "workload/task/tenant/other/web", Revision: 1, Generation: 1}
	ctx.Addresses = taken
}

var phpKept = []ImageResolution{{Ref: phpTag, Digest: phpRunning}}

func TestHeldDeployIsPlannedAgainWhenItsAddressIsTaken(t *testing.T) {
	x, extra, address, ctx := heldAdd(t)
	take(&ctx, address)
	if _, _, err := x.a.ResolveDeployImages(x.f.c, ctx, phpKept); err == nil {
		t.Fatal("the stale plan was accepted without the feature")
	}
	ctx.Features[FeatureHeldReplan] = true
	n, next, err := x.a.ResolveDeployImages(x.f.c, ctx, phpKept)
	if err != nil || next != nil {
		t.Fatal(err)
	}
	x.keep(n, nil)
	x.e, _ = x.a.Execution()
	if x.e.TagHeld() || x.e.ActiveOperation() != "redeploy" {
		t.Fatal("still held", x.e.ActiveOperation())
	}
	if now := taskAddress(t, x, extra); now == address || now == "" {
		t.Fatal("address", now)
	}
}

func TestHeldDeployThatNoPlanFitsEndsFailed(t *testing.T) {
	x, _, _, ctx := heldAdd(t)
	// Every address of the network is another app's.
	for i := range 256 {
		for _, prefix := range []string{"10.240.10.", "10.240.20."} {
			take(&ctx, prefix+strconv.Itoa(i))
		}
	}
	ctx.Features[FeatureHeldReplan] = true
	before := x.a.Revision()
	n, next, err := x.a.ResolveDeployImages(x.f.c, ctx, phpKept)
	if err != nil || next != nil {
		t.Fatal(err)
	}
	x.keep(n, nil)
	x.e, _ = x.a.Execution()
	if x.a.Revision() <= before || x.e.ActiveOperation() != "operation" || x.e.Status() != "Succeeded" {
		t.Fatal("the deploy before is not active", x.e.ActiveOperation(), x.e.Status())
	}
	got, found := x.a.Operation("redeploy")
	if !found || got.Status != "Closed" || !got.Failed || got.Reason == "" {
		t.Fatalf("history %+v", got)
	}
}

// Ending a held deploy leaves the failed one it was to replace as it was,
// and the next deploy takes its place as before.
func TestEndingAHeldDeployRestoresAFailedOne(t *testing.T) {
	x, edit, _ := refusedEditFixture(t)
	before := string(goal(x.a.d.Active))
	claims := string(goal(x.a.d.Claims))
	history := len(x.a.d.History)
	b, ctx := edit("fixed")
	for _, f := range []string{FeatureTagReplan, FeatureTagHoldPlan, FeatureFailedBase} {
		ctx.Features[f] = true
	}
	x.keep(x.a.BeginDeploy(x.a.Revision(), x.f.c, ctx, b, "fixed", "submitter", 1, false))
	x.keep(x.a.EndHeldDeploy("PLAN_INPUTS_UNAVAILABLE"))
	if string(goal(x.a.d.Active)) != before || string(goal(x.a.d.Claims)) != claims || len(x.a.d.History) != history+1 {
		t.Fatal("the failed deploy is not as it was", x.a.d.History)
	}
	b, ctx = edit("again")
	for _, f := range []string{FeatureTagReplan, FeatureTagHoldPlan, FeatureFailedBase} {
		ctx.Features[f] = true
	}
	x.keep(x.a.BeginDeploy(x.a.Revision(), x.f.c, ctx, b, "again", "submitter", 1, false))
}

// The tag moved and the address the held plan chose is taken: the deploy is
// planned again with the moved Task replaced.
func TestHeldDeployWithAMovedTagIsPlannedAgain(t *testing.T) {
	x, extra, address, ctx := heldAdd(t)
	take(&ctx, address)
	ctx.Features[FeatureHeldReplan] = true
	n, next, err := x.a.ResolveDeployImages(x.f.c, ctx, []ImageResolution{{Ref: phpTag, Digest: phpMoved}})
	if err != nil || next != nil {
		t.Fatal(err)
	}
	x.keep(n, nil)
	x.e, _ = x.a.Execution()
	if x.e.TagHeld() || x.e.ActiveOperation() != "redeploy" || taskAddress(t, x, extra) == address {
		t.Fatal("not planned again", x.e.ActiveOperation())
	}
	if len(x.e.d.TagMoved) != 1 || x.e.d.TagMoved[0].Refused != "" {
		t.Fatal("moved", x.e.d.TagMoved)
	}
}

// A deploy held by a build without the feature is stored as it was begun. Read
// back, it gets the old refusal from an entry without the feature, and leaves
// the hold or ends by one that has it; what it ends as reads back the same.
func TestHeldDeployReadBack(t *testing.T) {
	x, _, address, ctx := heldAdd(t)
	take(&ctx, address)
	_, _, before := x.a.ResolveDeployImages(x.f.c, ctx, phpKept)
	read := func(a Inventory) Inventory {
		raw, err := a.Encode()
		if err != nil {
			t.Fatal(err)
		}
		a, err = DecodeInventory(raw)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	old := read(x.a)
	if _, _, again := old.ResolveDeployImages(x.f.c, ctx, phpKept); before == nil || again == nil || again.Error() != before.Error() {
		t.Fatal("verdict", before, again)
	}
	ended, err := old.EndHeldDeploy("PLAN_INPUTS_UNAVAILABLE")
	if err != nil {
		t.Fatal(err)
	}
	live, ok := ended.Execution()
	restored, found := read(ended).Execution()
	if !ok || !found || string(goal(live)) != string(goal(restored)) || live.Status() != restored.Status() {
		t.Fatal("read back differs")
	}
	if _, _, a := ended.ResolveDeployImages(x.f.c, ctx, phpKept); a == nil {
		t.Fatal("resolved after its end")
	} else if _, _, b := read(ended).ResolveDeployImages(x.f.c, ctx, phpKept); b == nil || a.Error() != b.Error() {
		t.Fatal("verdict", a, b)
	}
}
