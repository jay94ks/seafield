// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/reconcile"
)

// A listener is lost by the key its server held: its claim and unfinished step
// are marked, nothing more can be sent for it, and a server with another key
// is not covered.
func TestLosingAListener(t *testing.T) {
	setup := func(f *fixture, input *Compose, ctx *PlanningContext) {
		ctx.Gateways[srvA] = ctx.Gateways[srvB]
		routeSetFixture(t, lineB)(f, input, ctx)
		input.Sfc.Ingress.Node = lineB.Node
	}
	change := func(input *Compose) {
		image("a", "b")(input)
		input.Sfc.Ingress.Routes = []IngressRouteDeclaration{lineB, lineA}
	}
	x := redeployedFixtureBegin(t, setup, change, func(ctx *PlanningContext) {
		ctx.Features[FeatureIngressRouteSet] = true
		ctx.Features[FeatureIngressLineClose] = true
		ctx.Features[FeatureTaskSurge] = true
	}, true)
	held := x.a.HeldListeners()
	if len(held) == 0 {
		t.Fatal("no listener held")
	}
	for _, l := range held {
		other := l.Owner
		other[0] ^= 1
		if _, err := x.a.LoseListeners(x.a.Revision(), l.Key, other, 7); err == nil {
			t.Fatal("a server with another key was covered")
		}
	}
	a := x.a
	for _, l := range held {
		next, err := a.LoseListeners(a.Revision(), l.Key, l.Owner, 7)
		if err != nil {
			t.Fatal(l.Key, err)
		}
		a = next
	}
	raw, err := a.Encode()
	if err != nil {
		t.Fatal(err, a.ValidateRefusal())
	}
	if a, err = DecodeInventory(raw); err != nil {
		t.Fatal(err)
	}
	if left := a.HeldListeners(); len(left) != 0 {
		t.Fatal("still held", left)
	}
	losses := a.ListenerLosses()
	if len(losses) == 0 {
		t.Fatal("no loss shown")
	}
	e, _ := a.Execution()
	for _, l := range held {
		stage, ok := e.Stage(l.Key)
		if !ok {
			continue
		}
		if stage.Journal.Pending != nil {
			t.Fatal("a command is still pending", l.Key)
		}
		if got := e.PrepareRefusal(l.Key); got != "LISTENER_NODE_REMOVED" {
			t.Fatal("prepare", got)
		}

	}
	if _, err := a.LoseListeners(a.Revision(), held[0].Key, held[0].Owner, 8); err == nil {
		t.Fatal("recorded twice")
	}
}

// A command prepared before the loss is not a pending command afterwards,
// which is what the control layer requires to let it be sent or take effect.
func TestLosingAListenerWithAPreparedCommand(t *testing.T) {
	f, input, ctx := replicaFixture(t)
	f.exits = true
	ctx.Gateways[srvA] = ctx.Gateways[srvB]
	routeSetFixture(t, lineB)(f, &input, &ctx)
	input.Sfc.Ingress.Node = lineB.Node
	b, err := CompileApp(input, f.c, ctx)
	if err != nil {
		t.Fatal(err)
	}
	shared, _ := state.New("submitter")
	a, _ := NewInventory(f.cluster, "tenant", "php-mysql", "deploy")
	if a, err = a.Begin(a.Revision(), f.c, ctx, b, "original", "submitter", 1, false); err != nil {
		t.Fatal(err)
	}
	execution, _ := a.Execution()
	x := &inventoryFixture{executionFixture: &executionFixture{f: f, b: b, e: execution, shared: shared, now: 100}, a: a}
	sent := ""
	for sent == "" {
		progress := false
		for _, step := range b.Steps() {
			stage, _ := x.e.Stage(step.Key)
			if stage.Command != nil || !x.e.dependencies(x.e.index(step.Key), x.now) {
				continue
			}
			progress = true
			if step.Kind == "ingress" {
				x.prepare(step.Key)
				sent = step.Key
				break
			}
			x.completeStep(step.Key)
		}
		if !progress {
			t.Fatal("no listener step becomes ready")
		}
	}
	x.sync()
	a = x.a
	current, _ := a.Execution()
	if view, _ := current.StageCommand(sent); !view.HasPending || view.Pending != reconcile.Prepared {
		t.Fatal("no prepared command", view.Pending)
	}
	for _, l := range a.HeldListeners() {
		if l.Key != sent {
			continue
		}
		if a, err = a.LoseListeners(a.Revision(), l.Key, l.Owner, 7); err != nil {
			t.Fatal(err)
		}
	}
	current, _ = a.Execution()
	if view, _ := current.StageCommand(sent); view.HasPending {
		t.Fatal("the held command would still be admitted")
	}
	if got := a.ValidateRefusal(); got != "" {
		t.Fatal(got)
	}
}
