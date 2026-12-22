// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/wait"
	"github.com/moby/moby/api/types/events"
)

// The step table keeps the order reconcileModules ran in before E2, and no
// step can wait forever without an event: each has a drift, or (managed,
// tenant retirements) returns its own deadline.
func TestModuleStepTableOrderAndBounds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := &Runtime{ctx: ctx, waits: wait.NewHub()}
	loop := r.moduleStepLoop()
	var names []string
	for _, s := range loop.Steps {
		names = append(names, s.Name)
		if s.Drift == 0 && s.Name != "managed" {
			t.Errorf("%s has no drift", s.Name)
		}
		var objects, books, modules bool
		for _, on := range s.On {
			objects = objects || on.Kind == wait.Wake && slices.Contains(on.Keys, wakeRaftObjects)
			modules = modules || on.Kind == wait.Wake && slices.Contains(on.Keys, wakeModulesKey)
			books = books || on.Kind == wait.Books && len(on.Keys) != 0
		}
		// E3: a step wakes on its own books or, without them, on any
		// committed object change; never on neither.
		if !modules || objects == books {
			t.Errorf("%s wakes on raft-objects=%v books=%v modules=%v", s.Name, objects, books, modules)
		}
	}
	want := []string{"clock-skew", "certificates", "certificate-bodies", "ingress-blocks", "checker-preparation", "route-gates", "image-build-artifacts", "image-build-drafts", "node-disks", "node-firewall", "dns-upstream-log", "root-containers", "node-storage", "ingress-grants", "managed", "system-network", "bridge-closures", "network-leaves", "cluster-apps", "cluster-app-ingress", "transit-policy", "role-budget", "cluster-images", "registries", "registry-routes", "ingress-tree", "ingress-tree-auto", "ingress-routable-advance", "external-registry-readers", "checker-cache", "node-lifecycle", "tenant-retirements"}
	if !slices.Equal(names, want) {
		t.Fatalf("steps %v", names)
	}
}

// The module error puts node-lifecycle first, as the joined pass error did.
func TestModuleErrorsLifecycleFirst(t *testing.T) {
	e := &moduleErrors{steps: make([]error, 3)}
	e.set(0, passStep("certificates", errors.New("a")))
	e.set(2, passStep("node-lifecycle", errors.New("b")))
	got := e.joined()
	if steps := failedSteps(got); !slices.Equal(steps, []string{"node-lifecycle", "certificates"}) {
		t.Fatalf("%v", steps)
	}
	e.set(0, nil)
	e.set(2, nil)
	if e.joined() != nil {
		t.Fatal("cleared errors still join")
	}
}

func TestEngineWaitEventsOwnContainersOnly(t *testing.T) {
	r := &Runtime{owner: "node-a", waits: wait.NewHub()}
	h := r.engineWaitEvents()
	own := events.Message{Type: events.ContainerEventType, Action: "start", Actor: events.Actor{Attributes: map[string]string{"org.sfc.owner": "node-a"}}}
	other := own
	other.Actor = events.Actor{Attributes: map[string]string{"org.sfc.owner": "node-b"}}
	exec := own
	exec.Action = "exec_start: sh"
	if !h.Wants(own) || h.Wants(other) || h.Wants(exec) {
		t.Fatal("wrong events wanted")
	}
	sub := r.waits.Watch("managed", wait.On(wait.Engine))
	defer sub.Close()
	if err := h.Handle(context.Background(), engine.EventsRecord{Seq: 1, Event: own}); err != nil {
		t.Fatal(err)
	}
	if why := sub.Reasons(); !slices.Equal(why, []string{"engine:container"}) {
		t.Fatalf("%v", why)
	}
	// EN4: a network connect or disconnect of an own container wakes too,
	// keyed by the app its labels name; the user's own and other network
	// actions do not.
	connect := events.Message{Type: events.NetworkEventType, Action: events.ActionConnect, Actor: events.Actor{Attributes: map[string]string{
		"container": "c1", "org.sfc.owner": "node-a", "org.sfc.key": "workload/task/shop/db/db"}}}
	disconnect := connect
	disconnect.Action = events.ActionDisconnect
	foreign := connect
	foreign.Actor = events.Actor{Attributes: map[string]string{"container": "c2"}}
	created := connect
	created.Action = events.ActionCreate
	if !h.Wants(connect) || !h.Wants(disconnect) || h.Wants(foreign) || h.Wants(created) {
		t.Fatal("wrong network events wanted")
	}
	if err := h.Handle(context.Background(), engine.EventsRecord{Seq: 2, Event: disconnect}); err != nil {
		t.Fatal(err)
	}
	if why := sub.Reasons(); !slices.Equal(why, []string{"engine:app:shop/db"}) {
		t.Fatalf("%v", why)
	}
	clusterApp := own
	clusterApp.Actor = events.Actor{Attributes: map[string]string{"org.sfc.owner": "node-a", "org.sfc.cluster-app": "sfc-web"}}
	if err := h.Handle(context.Background(), engine.EventsRecord{Seq: 3, Event: clusterApp}); err != nil {
		t.Fatal(err)
	}
	if why := sub.Reasons(); !slices.Equal(why, []string{"engine:cluster-app:sfc-web"}) {
		t.Fatalf("%v", why)
	}
}

// Route gate views end routeFlowPermitDuration after they are published;
// with a gate the route-gates step must come back before that, quiet or not.
func TestRouteGatesDueBeforeTheyEnd(t *testing.T) {
	r := &Runtime{}
	now := time.Unix(1000, 0)
	if !r.routeGatesDue(now).IsZero() {
		t.Fatal("no gate still sets a deadline")
	}
	r.routes.gates = map[[32]byte]*routePacketGate{{1}: {}}
	due := r.routeGatesDue(now)
	if due.IsZero() || !due.After(now) || due.Sub(now) >= routeFlowPermitDuration {
		t.Fatalf("due %s after publish, gates end at %s", due.Sub(now), routeFlowPermitDuration)
	}
}

// A gate a new flow creates outside the loop wakes the route-gates step, so
// a quiet node renews it before it ends instead of at the step's drift.
func TestNewRouteGateWakesRouteGatesStep(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := &Runtime{ctx: ctx, waits: wait.NewHub()}
	var on []wait.Source
	for _, s := range r.moduleStepLoop().Steps {
		if s.Name == "route-gates" {
			on = s.On
		}
	}
	sub := r.waits.Watch("route-gates", on...)
	defer sub.Close()
	r.routes.mu.Lock()
	first := r.routeGate([32]byte{1})
	again := r.routeGate([32]byte{1})
	r.routes.mu.Unlock()
	if first != again {
		t.Fatal("gate identity changed")
	}
	if why := sub.Reasons(); len(why) != 1 || why[0] != "wake:"+wakeRouteGates {
		t.Fatalf("new gate wake %v", why)
	}
	r.routes.mu.Lock()
	r.routeGate([32]byte{1})
	r.routes.mu.Unlock()
	if why := sub.Reasons(); len(why) != 0 {
		t.Fatalf("existing gate woke again %v", why)
	}
}

func TestBookCovers(t *testing.T) {
	books := []string{"control/access"}
	for read, want := range map[string]bool{
		"control/access": true, "control/access/*": true, "control/access/x": true, "control/access/x/*": true,
		"control/access-other": false, "control/members": false, "*": false, "control/*": false,
	} {
		if bookCovers(books, read) != want {
			t.Errorf("%q: want %v", read, want)
		}
	}
	if got := bookWakeKeys(books); !slices.Equal(got, []string{"control/access", "control/access/"}) {
		t.Fatal(got)
	}
}
