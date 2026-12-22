// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"encoding/json"
	"strings"
	"testing"
)

func reservedCompose(t *testing.T, edit func(string) string) Compose {
	t.Helper()
	raw := strings.ReplaceAll(composeFixture, "DIGEST", strings.Repeat("a", 64))
	c, err := ParseCompose([]byte(edit(raw)))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func smallNodes(ctx PlanningContext, memory uint64) PlanningContext {
	nodes := map[string]PlanningNode{}
	for id, n := range ctx.Nodes {
		n.Capacity.Memory = memory
		n.DefaultMemory = 512 << 20 // an unlimited container's cap: above every limit of the fixture
		nodes[id] = n
	}
	ctx.Nodes = nodes
	return ctx
}

// Idle apps with large limits fit by their reservations; the limit stays the
// cap; a plan without mem_reservation is the plan it always was.
func TestMemReservationReplacesTheLimitInTheBudget(t *testing.T) {
	f := makeFixture(t)
	ctx := smallNodes(contextFor(t, f), 100<<20) // under every mem_limit of the fixture
	if _, err := Compile(smallCompose(t), f.c, ctx); err == nil || !strings.Contains(err.Error(), "NODE_CAPACITY") {
		t.Fatal("limits above the node's budget were accepted without a reservation", err)
	}
	reserved := reservedCompose(t, func(s string) string {
		s = strings.ReplaceAll(s, "mem_limit: 128m", "mem_limit: 128m\n    mem_reservation: 32m")
		return strings.ReplaceAll(s, "mem_limit: 256m", "mem_limit: 256m\n    mem_reservation: 32m")
	})
	b, err := Compile(reserved, f.c, ctx)
	if err != nil {
		t.Fatal("reservations that fit were refused:", err)
	}
	for _, s := range b.d.Steps {
		if s.Kind != "task" {
			continue
		}
		need, err := stepNeed(s)
		if err != nil {
			t.Fatal(err)
		}
		if need.Memory != 32<<20 {
			t.Fatalf("step %s reserves %d, want its mem_reservation", s.Key, need.Memory)
		}
	}
	// Without mem_reservation the need is the limit, as before.
	plain, err := Compile(smallCompose(t), f.c, contextFor(t, f))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range plain.d.Steps {
		if s.Kind != "task" {
			continue
		}
		var v ComposeService
		if err := json.Unmarshal(s.Goal, &v); err != nil || v.MemoryReservation != "" {
			t.Fatal("a plan without mem_reservation grew one", err)
		}
	}
}

// A reservation above the limit, or zero, or above the cap an unlimited
// container gets, is refused with a fixed code.
func TestMemReservationIsBounded(t *testing.T) {
	f := makeFixture(t)
	ctx := contextFor(t, f)
	// Above its limit it is refused as soon as the file is read.
	raw := strings.ReplaceAll(composeFixture, "DIGEST", strings.Repeat("a", 64))
	raw = strings.ReplaceAll(raw, "mem_limit: 128m", "mem_limit: 128m\n    mem_reservation: 129m")
	if _, err := ParseCompose([]byte(raw)); err == nil || !strings.Contains(err.Error(), "INVALID_MEMORY_RESERVATION") {
		t.Fatal("a reservation above its limit was accepted", err)
	}
	for _, bad := range []string{"0", "5m", "6291455"} {
		if _, err := reservedMemory(ComposeService{Memory: "128m", MemoryReservation: bad}); err == nil {
			t.Fatalf("reservation %s is under the engine's 6 MiB minimum and was accepted", bad)
		}
	}
	if _, err := reservedMemory(ComposeService{Memory: "128m", MemoryReservation: "6m"}); err != nil {
		t.Fatal("the engine's minimum was refused:", err)
	}
	// No limit: bounded by what an unlimited container gets (DefaultMemory 128m).
	unlimited := reservedCompose(t, func(s string) string {
		s = strings.ReplaceAll(s, "    mem_limit: 128m\n", "    mem_reservation: 256m\n")
		return s
	})
	if _, err := Compile(unlimited, f.c, ctx); err == nil || !strings.Contains(err.Error(), "INVALID_MEMORY_RESERVATION") {
		t.Fatal("a reservation above the unlimited cap was accepted", err)
	}
}

// With a reservation the limit is no longer bounded by the budget, so it is
// bounded by the cap an unlimited container gets on that node for the tenant.
func TestMemReservationLimitStaysUnderTheCap(t *testing.T) {
	f := makeFixture(t)
	ctx := contextFor(t, f) // DefaultMemory 128m on both nodes
	huge := reservedCompose(t, func(s string) string {
		return strings.ReplaceAll(s, "mem_limit: 256m", "mem_limit: 100g\n    mem_reservation: 16m")
	})
	if _, err := Compile(huge, f.c, ctx); err == nil || !strings.Contains(err.Error(), "MEMORY_LIMIT_ABOVE_CAP") {
		t.Fatal("a limit above the tenant's cap passed behind a small reservation", err)
	}
	// Without a reservation the limit is bounded as before (the budget), no new code.
	plain := reservedCompose(t, func(s string) string { return strings.ReplaceAll(s, "mem_limit: 256m", "mem_limit: 100g") })
	if _, err := Compile(plain, f.c, ctx); err == nil || strings.Contains(err.Error(), "MEMORY_LIMIT_ABOVE_CAP") {
		t.Fatal("a plain limit above the node's memory must keep its old refusal", err)
	}
}

// A reservation can be added, raised or lowered on a running container in
// place; removing it needs a new container (the engine reads 0 as "leave it").
func TestMemReservationChangesInPlace(t *testing.T) {
	task := func(limit, reservation string) (GoalCommand, Step) {
		raw, _ := json.Marshal(ComposeService{Image: "i", Memory: limit, MemoryReservation: reservation})
		return GoalCommand{Kind: "task", Config: raw}, Step{Kind: "task", Goal: raw}
	}
	for _, c := range []struct {
		before, after string
		want          bool
	}{{"", "32m", true}, {"32m", "64m", true}, {"64m", "32m", true}, {"32m", "", false}} {
		original, _ := task("128m", c.before)
		_, step := task("128m", c.after)
		if got := taskSettingsOnly(original, step); got != c.want {
			t.Fatalf("reservation %q -> %q in place = %v, want %v", c.before, c.after, got, c.want)
		}
	}
}
