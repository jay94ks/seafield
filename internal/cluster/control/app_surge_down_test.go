// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"fmt"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/workload"
)

// finishDown drives a retirement the way the owners do, one target at a time
// in the order the inventory allows, and then finishes it.
func (x *appScenario) finishDown() {
	x.t.Helper()
	for round := 0; round < 32; round++ {
		_, i, _ := x.view()
		retirement, ok := i.Retirement()
		if !ok {
			return
		}
		moved := false
		for _, target := range retirement.Targets {
			key := target.Original.Step.Key
			if target.Closed || !i.CanRetire(key) {
				continue
			}
			x.closeTarget(target)
			moved = true
			break
		}
		if !moved {
			x.report("retire-finish", "", &AppRetirementProgress{}, nil)
			x.projectDNS()
			return
		}
	}
	x.t.Fatal("the down does not finish")
}

func (x *appScenario) closeTarget(target deployment.RetirementTarget) {
	x.t.Helper()
	key := target.Original.Step.Key
	x.releaseBinding(target.Original)
	_, i, _ := x.view()
	if target.Superseded {
		value, ok := i.SupersededDrain(key)
		if !ok {
			x.t.Fatal("no superseded drain value", key)
		}
		gone := ed25519.Sign(x.key(), schema.GoneBytes(x.f.p.Cluster, key, target.Original.Result.Generation, value))
		x.report("retire-gone", key, &AppRetirementProgress{Gone: gone}, nil)
		return
	}
	phase := func(name string) {
		x.t.Helper()
		x.report("retire-send", key, &AppRetirementProgress{Phase: name}, nil)
		_, i, _ := x.view()
		m, ok := i.Removal(key, name)
		if !ok {
			x.t.Fatal("original removal absent", key, name)
		}
		x.apply(m.Command)
		x.report("retire-collect", key, &AppRetirementProgress{Phase: name}, nil)
	}
	phase("drain")
	_, i, _ = x.view()
	drain, _ := i.Removal(key, "drain")
	gone := ed25519.Sign(x.key(), schema.GoneBytes(x.f.p.Cluster, key, target.Original.Result.Generation, []byte(drain.Command.Value)))
	x.report("retire-gone", key, &AppRetirementProgress{Gone: gone}, nil)
	phase("proof")
	phase("delete")
	x.releaseAddresses(key, target.Original.Native)
}

// surgingApp is an app whose image change runs old and new containers side by
// side; applied says whether the new generations reached their objects.
func surgingApp(t *testing.T, applied bool) (*appScenario, string) {
	t.Helper()
	f, app := beginImageReplacement(t)
	x := newAppScenario(t, f, app)
	if applied {
		x.applyAllowed()
	}
	return x, app
}

func (x *appScenario) down(id string) {
	x.t.Helper()
	_, i, _ := x.view()
	x.change(id, "down-app", i.Revision(), AppDown{Tenant: "tenant", App: x.app, Operation: id})
}

func (x *appScenario) gone(app string) {
	x.t.Helper()
	_, i, _ := x.view()
	if _, ok := i.Retirement(); ok {
		x.t.Fatal("still retiring")
	}
	for _, id := range []string{"web/node-a/r1", "web/node-a/r2"} {
		if o := x.f.s.Object(deployment.ResourceKey("task", "tenant", app, id)); o.Present {
			x.t.Fatal("object left", id, o.Generation)
		}
	}
}

func TestDownDuringASurge(t *testing.T) {
	for name, applied := range map[string]bool{"new generation applied": true, "nothing new sent": false} {
		t.Run(name, func(t *testing.T) {
			x, app := surgingApp(t, applied)
			x.cluster = buildinfo.MustFeatures(buildinfo.AppSurgeDownV1)
			x.down("stop")
			x.finishDown()
			x.gone(app)
			x.replay()
		})
	}
}

// The new generation's command is on its way when the down is committed:
// committed after the down it is refused, committed before it the down closes
// what it made, whenever it is collected.
func TestDownWithTheNewGenerationInFlight(t *testing.T) {
	for name, committed := range map[string]bool{"command committed after the down": false, "command committed, collected after the down": true} {
		t.Run(name, func(t *testing.T) {
			x, app := surgingApp(t, false)
			x.cluster = buildinfo.MustFeatures(buildinfo.AppSurgeDownV1)
			for x.applyAllowedExcept("task") {
			}
			_, _, e := x.view()
			key := ""
			for _, step := range e.Steps() {
				if step.Kind == "task" && e.ReplacementAllows(step.Key) {
					key = step.Key
					break
				}
			}
			if key == "" {
				t.Fatal("no new generation to send")
			}
			x.report("prepare", key, nil, nil)
			x.report("send", key, nil, nil)
			_, _, e = x.view()
			stage, _ := e.Stage(key)
			command := *stage.Command
			if committed {
				if result := x.apply(command); result.Code != state.Applied {
					t.Fatal("new generation refused", result)
				}
			}
			x.down("stop")
			if !committed {
				if result := x.apply(command); result.Code == state.Applied {
					t.Fatal("new generation created after the down")
				}
			}
			x.report("collect", key, nil, nil)
			x.finishDown()
			x.gone(app)
			x.replay()
		})
	}
}

// A down sent before the feature cannot finish; the same down sent again
// once the cluster has it does.
func TestStuckSurgeDownIsTakenUpAgain(t *testing.T) {
	x, app := surgingApp(t, true)
	x.down("stop")
	_, i, _ := x.view()
	retirement, _ := i.Retirement()
	for _, target := range retirement.Targets {
		if target.Superseded {
			t.Fatal("superseded without the feature")
		}
	}
	for _, target := range retirement.Targets {
		key := target.Original.Step.Key
		if target.Original.Step.Kind == "task" {
			x.report("retire-send", key, &AppRetirementProgress{Phase: "drain"}, nil)
			_, i, _ = x.view()
			m, _ := i.Removal(key, "drain")
			x.apply(m.Command)
			x.report("retire-collect", key, &AppRetirementProgress{Phase: "drain"}, nil)
		}
	}
	x.cluster = buildinfo.MustFeatures(buildinfo.AppSurgeDownV1)
	x.down("stop-again")
	x.finishDown()
	x.gone(app)
	x.replay()
}

// The owner of both generations left the cluster for good during the surge:
// node cleanup stands for the original, and a second one for the new
// generation once it is claimed.
func TestDownDuringASurgeOfARemovedServer(t *testing.T) {
	f, b, _ := managedDNSProjectionFixture(t)
	f.session.Scopes[0].Actions = append(f.session.Scopes[0].Actions, access.Deploy)
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	resources, _ := f.p.Resources(f.s)
	for id, tenant := range []string{"", "tenant"} {
		limit, _ := resources.Quotas.Limit(tenant, "node-b")
		expected := limit.Revision
		limit.Revision, limit.Capacity = 0, workload.Resources{CPU: 4e9, Memory: 256 << 20}
		f.apply(fmt.Sprintf("b-quota-%d", id), "set-node-quota", expected, limit, state.Applied)
		resources, _ = f.p.Resources(f.s)
	}
	const app = "first"
	managedDNSTaskCoreBegin(t, f, app, "10.80.2.2", "web", func(c *deployment.Compose, _ *deployment.PlanningContext) {
		s := c.Services["web"]
		s.Sfc.Node = "node-b"
		a := s.Networks["lan"]
		a.IPv4 = ""
		s.Networks["lan"] = a
		c.Services["web"] = s
	})
	x := newAppScenario(t, f, app)
	x.node = b
	x.run()
	x.edit("next", func(c *deployment.Compose) {
		web := c.Services["web"]
		web.Image = web.Image[:len(web.Image)-64] + strings.Repeat("b", 64)
		c.Services["web"] = web
	})
	x.applyAllowed()
	x.cluster = buildinfo.MustFeatures(buildinfo.AppSurgeDownV1)
	retireForTest(t, f, "node-b")
	x.node = f.node
	start, err := state.Encode(f.s)
	if err != nil {
		t.Fatal(err)
	}
	x.start, x.commands = start, nil
	cleanup := func(id string) {
		t.Helper()
		plan, err := f.p.PlanNodeCleanup(f.s, f.session, 2, NodeCleanupQuery{Node: "node-b"})
		if err != nil || !plan.Valid() {
			t.Fatal("plan", plan, err)
		}
		x.change(id, NodeCleanupAction, plan.Expected, NodeCleanupChange{Node: "node-b", Key: plan.Key})
	}
	cleanup("cleanup-b")
	x.down("stop")
	task := deployment.ResourceKey("task", "tenant", app, "web/node-b")
	_, i, _ := x.view()
	retirement, _ := i.Retirement()
	superseded := ""
	for _, target := range retirement.Targets {
		if target.Superseded && target.Original.Step.Kind == "task" {
			superseded = target.Original.Step.Key
		}
	}
	if superseded == "" {
		t.Fatal("no superseded target", task)
	}
	x.report("retire-abandoned", superseded, &AppRetirementProgress{}, nil)
	waiting := func() string {
		a, _, _ := x.view()
		entry := a.entries[appKey("tenant", app)]
		return appView(entry, entry.Inventory.Scope()).Retirement.Waiting
	}
	if got := waiting(); !strings.Contains(got, "sfcli node cleanup node-b' again") {
		t.Fatal("waiting reason", got)
	}
	cleanup("cleanup-b-new")
	_, i, _ = x.view()
	retirement, _ = i.Retirement()
	for _, target := range retirement.Targets {
		if target.Original.Step.Key == superseded && target.Superseded {
			t.Fatal("the new generation has no target of its own")
		}
	}
	x.closeAbandonedOriginals()
	if got := waiting(); got != "" {
		t.Fatal("still waiting", got)
	}
	if o := f.s.Object(superseded); o.Present {
		t.Fatal("object left", o.Generation)
	}
	x.replay()
}
