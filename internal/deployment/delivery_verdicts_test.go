// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// deliveryPlanning is the planning of a CD sync of x's input, changed by
// change: a CD command names no app feature.
func deliveryPlanning(t *testing.T, x *inventoryFixture, change func(*Compose)) (Inventory, Blueprint, PlanningContext) {
	t.Helper()
	for key, object := range x.shared.Objects("") {
		x.ctx.Current[key] = object
	}
	// What begin-app set is gone: a CD sync starts from the report's features.
	for _, name := range []string{FeatureIngressRouteSet, FeatureIngressLineClose} {
		delete(x.ctx.Features, name)
	}
	DeliveryVerdicts(&x.ctx, nil)
	change(&x.input)
	b, err := CompileApp(x.input, x.f.c, x.ctx)
	if err != nil {
		t.Fatal(err)
	}
	a := x.a
	return Delivery{deliveryRecord{Inventory: a.d}}.planningInventory(x.ctx), b, x.ctx
}

// deployedLines is an app a deploy of lines brought up, with the features
// every deploy of this line gets, after a second deploy wrote the lines in the
// order of then.
func deployedLines(t *testing.T, lines, then []IngressRouteDeclaration) *inventoryFixture {
	t.Helper()
	return redeployedFixtureBegin(t, func(f *fixture, input *Compose, ctx *PlanningContext) {
		DeliveryVerdicts(ctx, nil)
		ctx.Gateways[srvA] = ctx.Gateways[srvB]
		routeSetFixture(t, lines...)(f, input, ctx)
		input.Sfc.Ingress.Node = lines[0].Node
	}, setLines(then...), nil, true)
}

// settle ends a deploy that only kept what runs.
func settle(t *testing.T, x *inventoryFixture) {
	t.Helper()
	applyReplacementWave(t, x)
	observeIngresses(x)
	x.save(x.e.Finish(x.e.Revision(), x.now))
	x.sync()
	if x.e.Status() != "Succeeded" {
		t.Fatal("the deploy ended", x.e.Status())
	}
}

// A deploy reordered the lines of an app; CD turned on with the same file
// changes nothing and renames no listener.
func TestDeliveryAfterReorderedLinesChangesNothing(t *testing.T) {
	x := deployedLines(t, []IngressRouteDeclaration{lineA, lineB}, []IngressRouteDeclaration{lineB, lineA})
	settle(t, x)
	a, b, _ := deliveryPlanning(t, x, setLines(lineB, lineA))
	changes, err := a.Changes(b, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range changes {
		if c.Action == "Create" || c.Action == "Remove" || c.Action == "Replace" {
			t.Fatal("a CD sync of the same file changes", c.Key, c.Action)
		}
	}
}

// A CD sync that drops a node's last line closes its listener, as a deploy
// does.
func TestDeliveryClosesTheLastLineOfANode(t *testing.T) {
	x := deployedLines(t, []IngressRouteDeclaration{lineB, lineA}, []IngressRouteDeclaration{lineB, lineA})
	settle(t, x)
	a, b, _ := deliveryPlanning(t, x, setLines(lineB))
	if got := lineAction(t, a, b, lineKey(srvA)); got == "KeepOrphan" || got == "" {
		t.Fatal("the diff of the dropped line says", got)
	}
	replacement, err := a.ReplacementPlan(b, true)
	if err != nil {
		t.Fatal(err)
	}
	var closing []string
	for _, wave := range replacement.Waves {
		for _, ref := range wave.Targets {
			closing = append(closing, ref.Key)
		}
	}
	if len(closing) != 1 || closing[0] != lineKey(srvA) {
		t.Fatal("the sync takes down", closing)
	}
}

// An admin's trust change alone changes what a Task's binding holds. A CD app
// reports it; it recreates the container only with drift reconcile.
func TestDeliveryBindingNeedsDrift(t *testing.T) {
	for _, drift := range []string{"report", "reconcile"} {
		t.Run(drift, func(t *testing.T) {
			f := newDeliveryFixturePolicy(t, "automatic", drift)
			f.receive(f.body)
			f.start("first")
			f.completeDelivery()
			b := Blueprint{f.d.d.Candidate.Plan}
			// holds says what each live binding holds; other is db's before
			// the trust change.
			holds := func(other string) func(string) (Needs, bool) {
				return func(key string) (Needs, bool) {
					scope := f.d.d.Inventory
					service, err := ResourceIDFromKey("task", scope.Tenant, scope.App, key)
					if err != nil {
						return Needs{}, false
					}
					n, err := b.inputMetadata(service, [32]byte{1})
					if err != nil {
						t.Fatal(err)
					}
					n.Consumer, n.Generation = "consumer/"+key, 7
					if key == other {
						n.RegistrySources = append(n.RegistrySources, Source{Realm: "tenant", Object: "registry-login"})
					}
					return n, true
				}
			}
			task := ResourceKey("task", "tenant", f.d.d.Inventory.App, "db")
			status := func(bound func(string) (Needs, bool)) DeliveryStatus {
				ctx := f.ctx
				ctx.BoundNeeds = bound
				s, err := f.d.Status(f.f.c, ctx, f.now)
				if err != nil {
					t.Fatal(err)
				}
				return s
			}
			// With the binding the container was made with, and after it is
			// made again, nothing is left to do.
			if s := status(holds("")); s.EffectiveSync != "InSync" {
				t.Fatal("an unchanged binding reads", s.EffectiveSync, s.Changes)
			}
			if s := status(holds(task)); s.EffectiveSync != "OutOfSync" {
				t.Fatal("a changed binding reads", s.EffectiveSync, s.Changes)
			}
			ctx := f.ctx
			ctx.BoundNeeds = holds(task)
			d, err := f.d.Replan(f.d.Revision(), f.f.c, ctx)
			if err != nil {
				t.Fatal(err)
			}
			_, err = d.SyncAutomatic(d.Revision(), f.f.c, ctx, "again", "submitter", 1)
			var refused *InputError
			if drift == "report" && (!errors.As(err, &refused) || refused.Code != "CD_DRIFT_REPORT_ONLY") {
				t.Fatal("report only recreated a container", err)
			}
			if drift == "reconcile" && err != nil {
				t.Fatal("reconcile refuses", err)
			}
		})
	}
}

// An update transition plans as the deploy does: a route added with a new
// image retires the Task only, and a node's dropped last line retires its
// listener with prune off.
func TestDeliveryUpdateTransitionUnderVerdicts(t *testing.T) {
	added := lineB
	added.Path = "/api"
	for name, lines := range map[string][]IngressRouteDeclaration{
		"route added":  {lineB, lineA, added},
		"line dropped": {lineB},
	} {
		t.Run(name, func(t *testing.T) {
			x := redeployedFixtureBegin(t, func(f *fixture, input *Compose, ctx *PlanningContext) {
				DeliveryVerdicts(ctx, nil)
				ctx.Features["git-cd"] = true
				ctx.Gateways[srvA] = ctx.Gateways[srvB]
				routeSetFixture(t, lineB, lineA)(f, input, ctx)
				input.Sfc.Ingress.Node = lineB.Node
				policy := &DeliveryDeclaration{Enabled: true}
				policy.Source.Kind, policy.Source.Repository, policy.Source.Ref, policy.Source.Path = "git", "https://git.sfc.test/tenant/app.git", "refs/heads/main", "app.yaml"
				policy.Sync.Mode, policy.Sync.Drift = "manual", "report"
				policy.Poll, policy.Limits.Fetch, policy.Limits.Bytes, policy.Limits.Queued, policy.Limits.Active = 60, 30, 4<<20, 1, 1
				policy.Runtime.Mode, policy.Runtime.Expiry = "require-explicit-override", "manual-release"
				input.Sfc.Delivery = policy
			}, setLines(lineB, lineA), nil, true)
			settle(t, x)
			for key, object := range x.shared.Objects("") {
				x.ctx.Current[key] = object
			}
			setLines(lines...)(&x.input)
			web := x.input.Services["web"]
			if name == "route added" {
				web.Image = strings.ReplaceAll(web.Image, strings.Repeat("a", 64), strings.Repeat("b", 64))
				x.input.Services["web"] = web
			}
			b, err := CompileApp(x.input, x.f.c, x.ctx)
			if err != nil {
				t.Fatal(err)
			}
			actor := b.d.Actor
			candidate := deliveryCandidate{Plan: b.d, PolicyRevision: 1, InventoryRevision: x.a.Revision()}
			candidate.ID = candidateID(candidate)
			d := Delivery{deliveryRecord{Schema: 1, Revision: 1, PolicyRevision: 1, Principal: actor, Policy: *x.input.Sfc.Delivery, Inventory: x.a.d, CatalogFloor: b.d.CatalogRevision, Candidate: &candidate}}
			d.d.Approval = &deliveryApproval{Candidate: candidate.ID, Actor: actor, CatalogRevision: x.f.c.Revision()}
			next, err := d.BeginTransition(d.Revision(), x.f.c, x.ctx, actor, "update", "submitter", 1, DeliveryUpdate)
			if err != nil {
				t.Fatal(err)
			}
			var retired []string
			for _, target := range next.d.Inventory.Retirement.Targets {
				retired = append(retired, target.Original.Step.Key)
			}
			listener := lineKey(srvA)
			for _, key := range retired {
				if name == "route added" && strings.HasPrefix(key, "ingress/") {
					t.Fatal("adding a route takes down an ingress", retired)
				}
			}
			if name == "line dropped" && !slices.Contains(retired, listener) {
				t.Fatal("the dropped line's listener stays", retired)
			}
		})
	}
}
