// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"strings"
	"testing"
)

func workerPlaced(node string, nodes []string, perNode uint32) func(*Compose) {
	return func(c *Compose) {
		w := c.Services["worker"]
		w.Sfc.Node, w.Sfc.Nodes, w.Sfc.PerNode = node, nodes, perNode
		c.Services["worker"] = w
	}
}

// liveWorkers counts the Tasks and private inputs of the worker service that
// the inventory still holds.
func liveWorkers(x *inventoryFixture) (tasks, inputs int) {
	for _, c := range x.a.d.Claims {
		if c.Removed || !strings.Contains(c.Step.Key+"/", "/php-mysql/worker/") {
			continue
		}
		switch {
		case strings.HasPrefix(c.Step.Key, "workload/task/"):
			tasks++
		case strings.HasPrefix(c.Step.Key, "workload/inputs/"):
			inputs++
		}
	}
	return
}

// A service that is still in the file keeps one Task for each server and
// ordinal the file names, whatever changed about them.
func TestDeployRemovesTheTasksAServiceNoLongerNames(t *testing.T) {
	for name, c := range map[string]struct {
		from, to func(*Compose)
		want     int
	}{
		"a server less":     {workerPlaced("", []string{srvA, srvB}, 1), workerPlaced("", []string{srvA}, 1), 1},
		"another server":    {workerPlaced("", []string{srvA}, 1), workerPlaced("", []string{srvB}, 1), 1},
		"a place less":      {workerPlaced("", []string{srvA}, 2), workerPlaced("", []string{srvA}, 1), 1},
		"node to nodes":     {workerPlaced(srvA, nil, 0), workerPlaced("", []string{srvA, srvB}, 1), 2},
		"nodes back to one": {workerPlaced("", []string{srvA, srvB}, 1), workerPlaced(srvA, nil, 0), 1},
	} {
		t.Run(name, func(t *testing.T) {
			x := redeployedFixtureBegin(t, func(f *fixture, in *Compose, ctx *PlanningContext) {
				addWorker(f, in, ctx)
				c.from(in)
			}, c.to, func(ctx *PlanningContext) { ctx.Features[FeatureReplicaGone] = true }, true)
			r := x.e.d.Replacement
			if r == nil || r.Plan.BlockedCode != "" {
				t.Fatalf("plan: %+v", r)
			}
			runDeploy(t, x)
			tasks, inputs := liveWorkers(x)
			if tasks != c.want || inputs != c.want {
				t.Fatalf("%d Tasks and %d inputs are left, want %d: %+v", tasks, inputs, c.want, r.Plan)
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
}

// A service that left the file stays without a prune, and a deploy without
// the feature keeps the Task of a server that left the list.
func TestDeployKeepsWhatTheReplicaRuleDoesNotName(t *testing.T) {
	both := func(f *fixture, in *Compose, ctx *PlanningContext) {
		addWorker(f, in, ctx)
		workerPlaced("", []string{srvA, srvB}, 1)(in)
	}
	for name, c := range map[string]struct {
		to      func(*Compose)
		feature bool
	}{
		"service removed": {func(c *Compose) { delete(c.Services, "worker") }, true},
		"feature off":     {workerPlaced("", []string{srvA}, 1), false},
	} {
		t.Run(name, func(t *testing.T) {
			x := redeployedFixtureBegin(t, both, c.to, func(ctx *PlanningContext) { ctx.Features[FeatureReplicaGone] = c.feature }, true)
			if x.e.d.Replacement != nil {
				runDeploy(t, x)
			}
			if tasks, _ := liveWorkers(x); tasks != 2 {
				t.Fatalf("%d Tasks are left, want 2", tasks)
			}
		})
	}
}

// A Task left by a deploy made without the feature is listed for removal by
// the next plan, also when nothing of its service changed.
func TestDeployRemovesATaskLeftByAnEarlierDeploy(t *testing.T) {
	x := redeployedFixtureBegin(t, func(f *fixture, in *Compose, ctx *PlanningContext) {
		addWorker(f, in, ctx)
		workerPlaced("", []string{srvA, srvB}, 1)(in)
	}, workerPlaced("", []string{srvA}, 1), nil, true)
	if x.e.d.Replacement != nil {
		runDeploy(t, x)
	}
	if tasks, _ := liveWorkers(x); tasks != 2 {
		t.Fatalf("%d Tasks are left before the feature, want 2", tasks)
	}
	x.sync()
	for key, object := range x.shared.Objects("") {
		x.ctx.Current[key] = object
	}
	x.ctx.Features[FeatureReplicaGone] = true
	target, err := CompileApp(x.input, x.f.c, x.ctx)
	if err != nil {
		t.Fatal(err)
	}
	changes, err := x.a.Changes(target, false)
	if err != nil {
		t.Fatal(err)
	}
	removed := map[string]bool{}
	for _, c := range changes {
		if c.Action == "Remove" {
			removed[c.Key] = true
		}
	}
	left := ResourceKey("task", "tenant", "php-mysql", "worker/"+srvB+"/r1")
	inputs := strings.Replace(left, "workload/task/", "workload/inputs/", 1)
	if len(removed) != 2 || !removed[left] || !removed[inputs] {
		t.Fatalf("removed: %v", removed)
	}
}
