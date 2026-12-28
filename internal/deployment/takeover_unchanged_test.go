// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"maps"
	"strings"
	"testing"
)

// A service a finished deploy left as it was still has the claim of the
// deploy before it. A takeover that replaces it is not refused: the later
// deploy ran the same step.
func TestTakeoverAfterADeployThatLeftAServiceAlone(t *testing.T) {
	for _, sources := range []bool{false, true} {
		x := redeployedFixtureBegin(t, func(_ *fixture, input *Compose, _ *PlanningContext) {
			api := input.Services["web"]
			api.Networks = maps.Clone(api.Networks)
			input.Services["api"] = api
		}, func(c *Compose) {
			s := c.Services["api"]
			s.Image = strings.ReplaceAll(s.Image, strings.Repeat("a", 64), strings.Repeat("b", 64))
			c.Services["api"] = s
		}, func(ctx *PlanningContext) { ctx.Features[FeatureTaskSurge] = true }, true)
		finishWaves(t, x)
		both := func(from, to string) func(*Compose) {
			return func(c *Compose) {
				for _, n := range []string{"web", "api"} {
					s := c.Services[n]
					i := strings.Index(s.Image, "sha256:")
					s.Image = s.Image[:i+7] + strings.Repeat(to, 64)
					c.Services[n] = s
				}
			}
		}
		holdCurrentAddresses(x)
		next, b, err := nextDeploy(t, x, "third", true, both("", "c"))
		if err != nil {
			t.Fatal("third", err)
		}
		if why := next.ValidateRefusal(); why != "" {
			t.Fatal("third", why)
		}
		x.keep(next, nil)
		x.b = b
		x.e, _ = x.a.Execution()
		applyReplacementWave(t, x)
		x.sync()
		x.ctx.Features[FeatureTakeoverSources] = sources
		holdCurrentAddresses(x)
		next, _, err = nextDeploy(t, x, "fourth", true, both("", "d"))
		if err != nil || next.ValidateRefusal() != "" {
			t.Fatal("sources", sources, err, next.ValidateRefusal())
		}
	}
}
