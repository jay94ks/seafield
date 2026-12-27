// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"slices"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/containerops"
)

// A deploy that changes the listener's services and names a moved tag is
// planned again once the tag is resolved, and the listener keeps its native.
func TestServiceSetStaysWhenAMovedTagReplans(t *testing.T) {
	c := tagCompose(t)
	routeSetFixture(t, routeTo("app.test", "/", "web"))(nil, &c, nil)
	f := makeFixture(t)
	first := contextFor(t, f)
	original, err := Compile(c, f.c, first)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := state.New("submitter")
	if err != nil {
		t.Fatal(err)
	}
	x := inventoryFor(t, &executionFixture{f, original, Execution{}, shared, 100}, first)
	x.save(x.e.ResolveImages(x.e.Revision(), []ImageResolution{{Ref: phpTag, Digest: phpRunning}}))
	// Steps run in rounds, each when its dependencies hold.
	for progress := true; progress; {
		progress = false
		for _, step := range original.Steps() {
			stage, _ := x.e.Stage(step.Key)
			if stage.Result == nil && x.e.dependencies(x.e.index(step.Key), x.now) {
				x.completeStep(step.Key)
				progress = true
			}
		}
	}
	web := ResourceKey("task", "tenant", "php-mysql", "web")
	o := x.observation(web, true, false)
	o.TaskFact = &containerops.TaskFact{State: "running", ImageDigest: phpRunning}
	x.save(x.e.Observe(x.e.Revision(), signCompletion(x.executionFixture, o), x.now))
	for _, step := range original.Steps() {
		if step.Kind == "ingress" && len(step.Identity) != 0 {
			x.observe(step.Key, true, false)
		}
	}
	x.save(x.e.Finish(x.e.Revision(), x.now))
	x.sync()

	c.Sfc.Ingress.Routes = append(slices.Clone(c.Sfc.Ingress.Routes), routeTo("app.test", "/admin", "db"))
	planning := func() (Blueprint, PlanningContext) {
		b, ctx := x.current(c)
		for _, feature := range []string{FeatureTaskSurge, FeatureTagReplan, FeatureIngressRouteSet, FeatureIngressServiceSet} {
			ctx.Features[feature] = true
		}
		return b, ctx
	}
	b, ctx := planning()
	x.a = x.a.WithIngressRouteSet(true).WithIngressServiceSet(true)
	x.keep(x.a.BeginDeploy(x.a.Revision(), x.f.c, ctx, b, "redeploy", "submitter", 1, false))
	x.e, _ = x.a.Execution()
	if !x.e.TagHeld() {
		t.Fatal("deploy not held for its tags")
	}
	_, ctx = planning()
	n, next, err := x.a.ResolveDeployImages(x.f.c, ctx, []ImageResolution{{Ref: phpTag, Digest: phpMoved}})
	if err != nil || next != nil {
		t.Fatal("moved tag not planned again", err)
	}
	x.keep(n, nil)
	x.e, _ = x.a.Execution()
	key := ResourceKey("ingress", "tenant", "php-mysql", "http")
	if len(x.e.TagMoves()) != 1 || !slices.Contains(x.e.d.ServiceSets, key) {
		t.Fatalf("moves %+v, listeners keeping their native %v", x.e.TagMoves(), x.e.d.ServiceSets)
	}
}
