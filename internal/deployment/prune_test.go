// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"slices"
	"strings"
	"testing"
)

// addWorker puts a service beside web that nothing depends on.
func addWorker(_ *fixture, input *Compose, _ *PlanningContext) {
	worker := input.Services["web"]
	worker.Sfc.Node, worker.Sfc.Nodes, worker.Sfc.PerNode = srvA, nil, 0
	worker.DNS, worker.DNSSearch = nil, nil
	input.Services["worker"] = worker
}

// A pruning deploy stops what left the file last, in a wave of its own, as the
// only change of the deploy as well as beside new images.
func TestPruneStopsRemovedServicesLast(t *testing.T) {
	worker := ResourceKey("task", "tenant", "php-mysql", "worker")
	for name, change := range map[string]func(*Compose){
		"only change": func(c *Compose) { delete(c.Services, "worker") },
		"new web image": func(c *Compose) {
			delete(c.Services, "worker")
			web := c.Services["web"]
			web.Image = strings.ReplaceAll(web.Image, strings.Repeat("a", 64), strings.Repeat("b", 64))
			c.Services["web"] = web
		},
		"new images": func(c *Compose) {
			delete(c.Services, "worker")
			changeAllImages(*c)
		},
	} {
		t.Run(name, func(t *testing.T) {
			x := redeployedFixtureBegin(t, addWorker, change, func(ctx *PlanningContext) {
				ctx.Features["test-prune"] = true
				ctx.Features[FeaturePruneRemoved], ctx.Features[FeaturePruneAsked] = true, true
				ctx.Features[FeatureReplaceAll] = name == "new images"
			}, true)
			r := x.e.d.Replacement
			if r == nil || r.Plan.BlockedCode != "" || len(r.Plan.Waves) == 0 {
				t.Fatalf("plan: %+v", r)
			}
			last := r.Plan.Waves[len(r.Plan.Waves)-1]
			if !r.Plan.All {
				stops := slices.ContainsFunc(last.Targets, func(ref ObjectRef) bool { return ref.Key == worker })
				if !r.Plan.Prune || !last.Close || !stops {
					t.Fatalf("the removed service does not stop last: %+v", r.Plan)
				}
			}
			runDeploy(t, x)
			if at := x.a.claim(worker); at >= 0 && !x.a.d.Claims[at].Removed {
				t.Fatal("the removed service still runs")
			}
			raw, err := x.a.Encode()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := DecodeInventory(raw); err != nil {
				t.Fatal("the finished record does not decode:", err)
			}
		})
	}
	t.Run("kept without the request", func(t *testing.T) {
		x := redeployedFixtureBegin(t, addWorker, func(c *Compose) { delete(c.Services, "worker") }, nil, true)
		if x.e.d.Replacement != nil {
			t.Fatalf("plan: %+v", x.e.d.Replacement.Plan)
		}
		if at := x.a.claim(worker); at < 0 || x.a.d.Claims[at].Removed {
			t.Fatal("a service was removed without prune")
		}
	})
}
