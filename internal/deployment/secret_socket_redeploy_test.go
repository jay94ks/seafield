// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"fmt"
	"slices"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

// The same app.yaml after a secret read over sfev.sock changed: the socket
// Task mutates in place under the same generation and the redeploy finishes.
func TestSocketOnlyRedeployUpdatesTheTaskInPlace(t *testing.T) {
	revision := 0
	x := redeployedFixtureIn(t, func(_ *fixture, input *Compose, ctx *PlanningContext) {
		web := input.Services["web"]
		web.Sfc.Socket = slices.Clone(web.Sfc.Sources[len(web.Sfc.Sources)-1:])
		web.Sfc.Sources, web.Secrets, web.Sfc.SecretEnv = nil, nil, nil
		web.Sfc.Node, web.Sfc.Nodes, web.Sfc.PerNode = "node-a", nil, 0
		input.Services["web"] = web
		ctx.Features["secret-socket"] = true
		// Only the socket's own source (overrides) gets a new value.
		ctx.SecretRevisions = func(sources []Source) string {
			out := ""
			for _, source := range sources {
				out += source.Object + "=0;"
				if source.Object == "overrides" {
					out += fmt.Sprint(revision)
				}
			}
			return out
		}
	}, func(*Compose) { revision++ }, nil)
	before := map[string]Claim{}
	for _, c := range x.a.Claims() {
		before[c.Step.Key] = c
	}
	db := ResourceKey("task", "tenant", "php-mysql", "web")
	changes, err := x.a.Changes(x.b, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, retiring := x.a.Retirement(); retiring || x.e.d.Replacement != nil {
		t.Fatalf("socket secret change stopped a container: %+v", changes)
	}
	for _, c := range changes {
		if c.Key == db && c.Action != "RuntimeUpdate" || c.Key != db && c.Action != "Keep" && c.Action != "RuntimeUpdate" {
			t.Fatal("socket secret change:", c.Key, c.Action, c.Reason)
		}
	}
	for round := 0; round < 32; round++ {
		pending := false
		for _, step := range x.b.Steps() {
			stage, _ := x.e.Stage(step.Key)
			if stage.Result != nil {
				continue
			}
			pending = true
			if x.e.dependencies(x.e.index(step.Key), x.now) {
				x.completeStep(step.Key)
				x.sync() // the leader advances the inventory with every commit
			}
		}
		if !pending {
			break
		}
	}
	x.save(x.e.Finish(x.e.Revision(), x.now))
	x.sync()
	if x.e.Status() != "Succeeded" {
		t.Fatalf("status %s", x.e.Status())
	}
	stage, _ := x.e.Stage(db)
	if stage.Result == nil || stage.Result.Code != state.Applied || stage.Result.Generation != before[db].Result.Generation || stage.Result.Revision <= before[db].Result.Revision {
		t.Fatal("socket renewal made a new generation or kept the old goal")
	}
}
