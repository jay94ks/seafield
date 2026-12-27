// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"slices"
	"strings"
	"testing"
)

// The first deployment of an app registered from an export stops the old
// containers on every node with old owners, after what the new ones need, and
// no Task starts before all of them are stopped. Later deployments keep the
// running Tasks, and "down" forgets the steps.
func TestOldContainersStopBeforeAnyTaskStarts(t *testing.T) {
	f := makeFixture(t)
	ctx := contextFor(t, f)
	owners := map[string][]string{srvA: {strings.Repeat("a", 64) + "/" + strings.Repeat("b", 64)}, srvB: {strings.Repeat("a", 64) + "/" + strings.Repeat("c", 64)}, "node-gone": {"x/y"}}
	ctx.OldContainers = map[string]map[string][]string{"php-mysql": owners}
	b, err := Compile(smallCompose(t), f.c, ctx)
	if err != nil {
		t.Fatal(err)
	}
	x := runFixture(t)
	x.f, x.b = f, b
	inv := inventoryFor(t, x, ctx)

	stopA, stopB := ResourceKey("stop-old", "tenant", "php-mysql", srvA), ResourceKey("stop-old", "tenant", "php-mysql", srvB)
	var stops []Step
	var inputs, fetches []string
	for _, s := range b.Steps() {
		switch s.Kind {
		case "fetch-images":
			fetches = append(fetches, s.Key)
		case "stop-old":
			stops = append(stops, s)
		case "inputs":
			inputs = append(inputs, s.Key)
		}
	}
	if len(stops) != 2 || stops[0].Key != stopA || stops[1].Key != stopB {
		t.Fatalf("stop steps: %+v", stops)
	}
	// web starts only after db is healthy, so its inputs come after the stop.
	dbInputs, webInputs := ResourceKey("inputs", "tenant", "php-mysql", "db"), ResourceKey("inputs", "tenant", "php-mysql", "web")
	if !slices.Contains(inputs, dbInputs) || !slices.Contains(stops[0].Dependencies, Dependency{dbInputs, Applied}) {
		t.Fatalf("the stop does not wait for db's inputs: %+v", stops[0].Dependencies)
	}
	if slices.Contains(stops[0].Dependencies, Dependency{webInputs, Applied}) {
		t.Fatal("the stop waits for inputs that come only after it")
	}

	if len(fetches) == 0 {
		t.Fatal("no node confirms its images")
	}
	for _, key := range fetches {
		if !slices.Contains(stops[0].Dependencies, Dependency{key, Applied}) {
			t.Fatal("the stop does not wait for the images of", key)
		}
	}
	last := fetches[len(fetches)-1]

	db, web := ResourceKey("task", "tenant", "php-mysql", "db"), ResourceKey("task", "tenant", "php-mysql", "web")
	for _, s := range b.Steps() {
		if s.Kind != "stop-old" && s.Key != last && s.Key != web && s.Key != ResourceKey("inputs", "tenant", "php-mysql", "web") {
			inv.completeStep(s.Key)
		}
	}
	if inv.e.ActivationReady(db) || !slices.Equal(inv.e.OldStopsPending(), []string{srvA, srvB}) {
		t.Fatalf("a Task may start beside the old containers: %v", inv.e.OldStopsPending())
	}
	// One node has not got its images: nothing is stopped anywhere.
	if _, _, err := inv.e.Prepare(f.c, inv.e.Revision(), stopA, inv.shared.Object(stopA), inv.now); err == nil {
		t.Fatal("a stop goes ahead without every node's images")
	}
	inv.completeStep(last)
	inv.completeStep(stopA)
	if inv.e.ActivationReady(db) || !slices.Equal(inv.e.OldStopsPending(), []string{srvB}) {
		t.Fatalf("one node has not stopped: %v", inv.e.OldStopsPending())
	}
	inv.completeStep(stopB)
	if !inv.e.ActivationReady(db) {
		t.Fatal("db does not start after every node stopped")
	}
	// web waits for a healthy db, so it comes after the stops.
	inv.completeStep(web)
	inv.completeStep(ResourceKey("inputs", "tenant", "php-mysql", "web"))
	if status := inv.e.Status(); status != "Succeeded" {
		inv.save(inv.e.Finish(inv.e.Revision(), inv.now))
	}
	inv.sync()
	if inv.e.Status() != "Succeeded" || !inv.a.Deployed() {
		t.Fatal("status", inv.e.Status(), inv.a.Deployed())
	}

	later, _ := inv.current(smallCompose(t))
	changes, err := inv.a.Changes(later, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range changes {
		if c.Action != "Keep" {
			t.Fatalf("a later deployment changes %s: %s %s", c.Key, c.Action, c.Reason)
		}
	}

	inv.keep(inv.a.Retire(inv.a.Revision(), f.c, "alice", "down", "submitter", 1, nil, true))
	for _, key := range []string{stopA, stopB} {
		if _, ok := inv.a.Removal(key, "delete"); !ok {
			t.Fatal("down does not delete", key)
		}
		if _, ok := inv.a.Removal(key, "drain"); ok {
			t.Fatal("down drains", key)
		}
	}
	for _, key := range []string{stopA, stopB} {
		m, _ := inv.a.Removal(key, "delete")
		inv.keep(inv.a.SendRemoval(inv.a.Revision(), f.c, "alice", key, "delete"))
		inv.apply(m.Command)
		inv.keep(inv.a.SettleRemoval(inv.a.Revision(), key, "delete", inv.shared))
		if inv.shared.Object(key).Present {
			t.Fatal("the goal stays", key)
		}
	}
}

// A cordoned node takes no new Task and still runs the old containers.
func TestOldContainersOfACordonedNodeAreStopped(t *testing.T) {
	f := makeFixture(t)
	ctx := contextFor(t, f)
	cordoned := ctx.Nodes[srvB]
	cordoned.Draining = true
	ctx.Nodes[srvB] = cordoned
	ctx.OldContainers = map[string]map[string][]string{"php-mysql": {srvB: {"old/owner"}}}
	c, err := ParseCompose([]byte("name: php-mysql\nservices:\n  web:\n    image: docker.io/library/php@sha256:" + strings.Repeat("a", 64) + "\n    networks: {lan: null}\n    x-sfc: {node: " + srvA + "}\nnetworks:\n  lan: {x-sfc: {mtu: 1280, pools: {" + srvA + ": {cidr: 10.81.1.0/24, gateway: 10.81.1.1}}}}\n"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := Compile(c, f.c, ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(b.Steps(), func(s Step) bool { return s.Key == ResourceKey("stop-old", "tenant", "php-mysql", srvB) }) {
		t.Fatal("the cordoned node keeps its old containers running")
	}
}

// Neither step of the cutover starts while the deploy still resolves a tag.
func TestCutoverWaitsForTagResolution(t *testing.T) {
	f := makeFixture(t)
	ctx := contextFor(t, f)
	ctx.OldContainers = map[string]map[string][]string{"php-mysql": {srvA: {"old/owner"}}}
	c, err := ParseCompose([]byte("name: php-mysql\nservices:\n  web:\n    image: docker.io/library/php:8\n    networks: {lan: null}\n    x-sfc: {node: " + srvA + "}\nnetworks:\n  lan: {x-sfc: {mtu: 1280, pools: {" + srvA + ": {cidr: 10.81.1.0/24, gateway: 10.81.1.1}}}}\n"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := Compile(c, f.c, ctx)
	if err != nil {
		t.Fatal(err)
	}
	x := runFixture(t)
	x.f, x.b = f, b
	inv := inventoryFor(t, x, ctx)
	fetch := ResourceKey("fetch-images", "tenant", "php-mysql", srvA)
	for _, s := range b.Steps() {
		if s.Kind != "task" && s.Kind != "fetch-images" && s.Kind != "stop-old" {
			inv.completeStep(s.Key)
		}
	}
	i := inv.e.index(fetch)
	if i < 0 || !inv.e.ImagesPending() {
		t.Fatal("no fetch step, or no tag to resolve", i)
	}
	if inv.e.dependencies(i, inv.now) {
		t.Fatal("images are confirmed before the tag has a digest")
	}
}
