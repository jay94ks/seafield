// SPDX-License-Identifier: Apache-2.0

package app

import (
	"slices"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/ingress"
)

func TestDroppedRowsStandUntilRefusedOrOutOfTime(t *testing.T) {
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
	at := time.Unix(1000, 0)
	var d droppedRows
	d.observe(1, []ownedBackend{row("a", "one", 1), row("a", "two", 1), row("b", "other", 1)}, at)
	d.observe(2, []ownedBackend{row("a", "two", 1), row("b", "other", 1)}, at)
	if got := tasks(d.standing(at, yes)); !slices.Equal(got, []string{"one"}) {
		t.Fatal(got)
	}
	// An older index changes nothing, and the time does not start again.
	d.observe(1, []ownedBackend{row("a", "one", 1)}, at.Add(time.Second))
	d.observe(3, []ownedBackend{row("a", "two", 1), row("b", "other", 1)}, at.Add(20*time.Second))
	if got := tasks(d.standing(at.Add(29*time.Second), yes)); !slices.Equal(got, []string{"one"}) {
		t.Fatal(got)
	}
	if got := d.standing(at.Add(droppedRowTime), yes); len(got) != 0 {
		t.Fatal("still held", tasks(got))
	}
	// The newest change of a listener replaces what it dropped before.
	d.observe(4, []ownedBackend{row("b", "other", 1)}, at)
	d.observe(5, []ownedBackend{row("a", "three", 1), row("b", "other", 1)}, at)
	d.observe(6, []ownedBackend{row("b", "other", 1)}, at)
	if got := tasks(d.standing(at, yes)); !slices.Equal(got, []string{"three"}) {
		t.Fatal(got)
	}
	// A refused row is gone for good.
	if got := d.standing(at, func(ownedBackend) bool { return false }); len(got) != 0 {
		t.Fatal(tasks(got))
	}
	d.observe(7, []ownedBackend{row("b", "other", 1)}, at)
	if got := d.standing(at, yes); len(got) != 0 {
		t.Fatal("came back", tasks(got))
	}
}
