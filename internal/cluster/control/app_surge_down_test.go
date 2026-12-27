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
	// Containers stop first: an address is released once every container that
	// may hold it as a name answer has stopped, and before its network goes.
	var closed []deployment.RetirementTarget
	release := func() {
		for _, target := range closed {
			x.releaseAddresses(target.Original.Step.Key, target.Original.Native)
		}
		closed = nil
	}
	for round := 0; round < 32; round++ {
		_, i, _ := x.view()
		retirement, ok := i.Retirement()
		if !ok {
			return
		}
		var next *deployment.RetirementTarget
		for n, target := range retirement.Targets {
			if target.Closed || !i.CanRetire(target.Original.Step.Key) {
				continue
			}
			if next == nil || next.Original.Step.Kind != "task" && target.Original.Step.Kind == "task" {
				next = &retirement.Targets[n]
			}
		}
		if next == nil {
			release()
			x.report("retire-finish", "", &AppRetirementProgress{}, nil)
			x.projectDNS()
			return
		}
		if next.Original.Step.Kind != "task" {
			release()
		}
		x.closeTarget(*next)
		if !next.Superseded {
			closed = append(closed, *next)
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
		gone := ed25519.Sign(x.keyOf(key), schema.GoneBytes(x.f.p.Cluster, key, target.Original.Result.Generation, value))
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
	gone := ed25519.Sign(x.keyOf(key), schema.GoneBytes(x.f.p.Cluster, key, target.Original.Result.Generation, []byte(drain.Command.Value)))
	x.report("retire-gone", key, &AppRetirementProgress{Gone: gone}, nil)
	phase("proof")
	phase("delete")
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
	for name, run := range map[string]struct{ committed, lost bool }{
		"command committed after the down":            {},
		"command committed, collected after the down": {committed: true},
		"the answer lost, command refused":            {lost: true},
		"the answer lost, command committed":          {committed: true, lost: true},
	} {
		committed := run.committed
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
			// The owner reports the code of a refused command with its
			// collect. One that lost the answer sends the command again.
			var refused *state.Code
			if !committed {
				if run.lost {
					x.report("unknown", key, nil, nil)
					x.report("replay", key, nil, nil)
					x.report("send", key, nil, nil)
				}
				result := x.apply(command)
				if result.Code == state.Applied {
					t.Fatal("new generation created after the down")
				}
				refused = &result.Code
			}
			x.reportRefused("collect", key, nil, nil, refused)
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
			var refused *state.Code
			if result := x.apply(m.Command); result.Code != state.Applied {
				refused = &result.Code
			}
			x.reportRefused("retire-collect", key, &AppRetirementProgress{Phase: "drain"}, nil, refused)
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
		entry, _ := a.lookup(appKey("tenant", app))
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

// A down in the second surge wave: one server's new generation is already the
// claim, and the other server runs two generations.
func TestDownDuringALaterSurgeWave(t *testing.T) {
	f, b, _ := managedDNSProjectionFixture(t)
	f.session.Scopes[0].Actions = append(f.session.Scopes[0].Actions, access.Deploy)
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	resources, _ := f.p.Resources(f.s)
	for id, tenant := range []string{"", "tenant"} {
		for _, node := range []string{"node-a", "node-b"} {
			limit, _ := resources.Quotas.Limit(tenant, node)
			expected := limit.Revision
			limit.Revision, limit.Capacity = 0, workload.Resources{CPU: 4e9, Memory: 256 << 20}
			f.apply(fmt.Sprintf("%s-quota-%d", node, id), "set-node-quota", expected, limit, state.Applied)
			resources, _ = f.p.Resources(f.s)
		}
	}
	const app = "first"
	managedDNSTaskCoreBegin(t, f, app, "10.80.1.2", "web", func(c *deployment.Compose, _ *deployment.PlanningContext) {
		web := c.Services["web"]
		a := web.Networks["lan"]
		a.IPv4, a.Aliases = "", nil
		web.Networks = map[string]deployment.Attachment{"lan": a}
		web.Sfc.Node = "node-a"
		c.Services["web"] = web
		api := web
		api.Sfc.Node = "node-b"
		c.Services["api"] = api
	})
	x := newAppScenario(t, f, app)
	x.keys = map[[32]byte]ed25519.PrivateKey{[32]byte(b.Public().(ed25519.PublicKey)): b}
	x.run()
	x.edit("next", func(c *deployment.Compose) {
		for name, s := range c.Services {
			s.Image = s.Image[:len(s.Image)-64] + strings.Repeat("b", 64)
			c.Services[name] = s
		}
	})
	second := ""
	for round := 0; ; round++ {
		_, i, e := x.view()
		r, ok := e.Replacement()
		if ok && r.Waves == 2 && r.Wave == 2 && r.Phase == "surging" {
			second = r.Node
			break
		}
		if round == 40 {
			t.Fatal("no second wave", r.Phase, r.Wave, r.Waves)
		}
		if _, retiring := i.Retirement(); retiring {
			x.closeOriginals()
			continue
		}
		if !x.applyAllowed() {
			x.report("advance-wave", "", nil, nil)
		}
	}
	x.applyAllowed()
	x.cluster = buildinfo.MustFeatures(buildinfo.AppSurgeDownV1)
	x.down("stop")
	_, i, _ := x.view()
	retirement, _ := i.Retirement()
	superseded := 0
	for _, target := range retirement.Targets {
		if target.Superseded && target.Original.Step.Kind == "task" {
			superseded++
			if target.Original.Step.Node != second {
				t.Fatal("superseded on", target.Original.Step.Node)
			}
		}
	}
	if superseded != 1 {
		t.Fatal("superseded originals", superseded)
	}
	x.finishDown()
	_, i, _ = x.view()
	for _, claim := range i.Claims() {
		if !claim.Removed && !claim.Retained {
			t.Fatal("claim left", claim.Step.Key)
		}
	}
	x.replay()
}
