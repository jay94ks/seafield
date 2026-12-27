// SPDX-License-Identifier: Apache-2.0

package app

import (
	"slices"
	"testing"

	"github.com/jay94ks/seafield/internal/ingress"
)

func TestDroppedRowsStandUntilRefused(t *testing.T) {
	row := func(listener, task string, generation uint64) ownedBackend {
		return ownedBackend{Key: listener, Service: task, Backend: ingress.BackendSpec{Task: task, Generation: generation}}
	}
	tasks := func(rows []ownedBackend) (out []string) {
		for _, o := range rows {
			out = append(out, o.Backend.Task)
		}
		slices.Sort(out)
		return
	}
	yes := func(ownedBackend) bool { return true }
	var d droppedRows
	d.observe(1, []ownedBackend{row("a", "one", 1), row("a", "two", 1), row("b", "other", 1)})
	d.observe(2, []ownedBackend{row("a", "two", 1), row("b", "other", 1)})
	if got := tasks(d.standing(yes)); !slices.Equal(got, []string{"one"}) {
		t.Fatal(got)
	}
	// An older index changes nothing.
	d.observe(1, []ownedBackend{row("a", "one", 1)})
	d.observe(3, []ownedBackend{row("a", "two", 1), row("b", "other", 1)})
	// A deploy that stays unhealthy for long keeps the row.
	if got := tasks(d.standing(yes)); !slices.Equal(got, []string{"one"}) {
		t.Fatal(got)
	}
	// A later change keeps what an earlier one dropped: the listener may
	// still stand on it.
	d.observe(4, []ownedBackend{row("b", "other", 1)})
	d.observe(5, []ownedBackend{row("a", "three", 1), row("b", "other", 1)})
	d.observe(6, []ownedBackend{row("b", "other", 1)})
	if got := tasks(d.standing(yes)); !slices.Equal(got, []string{"one", "three", "two"}) {
		t.Fatal(got)
	}
	// A refused row is gone for good.
	if got := d.standing(func(ownedBackend) bool { return false }); len(got) != 0 {
		t.Fatal(tasks(got))
	}
	d.observe(7, []ownedBackend{row("b", "other", 1)})
	if got := d.standing(yes); len(got) != 0 {
		t.Fatal("came back", tasks(got))
	}
}

// The held rows come back after a restart, and are written only when they
// change.
func TestDroppedRowsSurviveARestart(t *testing.T) {
	var d droppedRows
	row := ownedBackend{Key: "ingress/a", Service: "web", Backend: ingress.BackendSpec{Task: "workload/task/a", Generation: 3}}
	d.observe(1, []ownedBackend{row})
	d.observe(2, nil)
	raw, err := d.stored()
	if err != nil || raw == nil {
		t.Fatal("not stored", err)
	}
	var next droppedRows
	if err := next.load(raw); err != nil {
		t.Fatal(err)
	}
	all := func(ownedBackend) bool { return true }
	if got := next.standing(all); len(got) != 1 || got[0].Backend.Generation != 3 {
		t.Fatal("not held after a restart", got)
	}
	if raw, _ := next.stored(); raw != nil {
		t.Fatal("written without a change")
	}
	next.standing(func(ownedBackend) bool { return false })
	if raw, _ := next.stored(); raw == nil {
		t.Fatal("forgetting is not stored")
	}
}

// A row dropped while sfcd was not running is held after the restart.
func TestDroppedRowsSeeADropDuringARestart(t *testing.T) {
	var d droppedRows
	row := ownedBackend{Key: "ingress/a", Service: "web", Backend: ingress.BackendSpec{Task: "workload/task/a", Generation: 3}}
	d.observe(1, []ownedBackend{row})
	raw, err := d.stored()
	if err != nil || raw == nil {
		t.Fatal("not stored", err)
	}
	var next droppedRows
	if err := next.load(raw); err != nil {
		t.Fatal(err)
	}
	next.observe(2, nil)
	if got := next.standing(func(ownedBackend) bool { return true }); len(got) != 1 {
		t.Fatal("not held", got)
	}
}
