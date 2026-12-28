// SPDX-License-Identifier: Apache-2.0

package deployment

import "testing"

// A finished deploy that changed nothing of web leaves its container with the
// command of the deploy before it. A stalled deploy after that one is taken
// over as usual: with app-takeover-sources too.
func TestTakeoverOfAContainerAnEarlierDeployLeftAlone(t *testing.T) {
	for _, sources := range []bool{false, true} {
		x := redeployedFixtureIn(t, func(*fixture, *Compose, *PlanningContext) {}, func(*Compose) {}, func(ctx *PlanningContext) {
			ctx.Features[FeatureTaskSurge] = true
		})
		x.all()
		first := ResourceKey("task", "tenant", "php-mysql", "web/"+srvA+"/r1")
		if stage, _ := x.e.Stage(first); !stage.Noop {
			t.Fatal("fixture: the second deploy is not a Noop of web")
		}
		x.ctx.Features[FeatureTakeoverSources] = sources
		next, b, err := nextDeploy(t, x, "stuck", false, image("a", "b"))
		if err != nil {
			t.Fatal(err)
		}
		x.keep(next, nil)
		x.b = b
		x.e, _ = x.a.Execution()
		applyReplacementWave(t, x)
		x.observe(first, false, false)
		x.sync()
		next, _, err = nextDeploy(t, x, "fix", true, image("a", "c"))
		if err != nil {
			t.Fatal("sources", sources, err)
		}
		if why := next.ValidateRefusal(); why != "" {
			t.Fatal("sources", sources, why)
		}
	}
}
