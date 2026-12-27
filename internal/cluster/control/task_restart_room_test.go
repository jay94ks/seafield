// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"fmt"
	"testing"

	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
)

func userRestartRow(op string, phase checker.ControlPhase) TaskRestartRecord {
	raw, _ := json.Marshal(TaskRestartChange{Operation: op})
	r := TaskRestartRecord{Origin: UserOperation{Change: Change{Payload: raw}}}
	if phase != "" {
		r.Control = &checker.ContainerControl{Phase: phase}
	}
	return r
}

// A long-lived app's restart list lets its oldest finished user restarts
// go (근본 수정 6); restarts still running are never dropped, and a list
// full of them still refuses.
func TestTaskRestartRoomDropsOldestFinished(t *testing.T) {
	var e appEntry
	e.TaskRestarts = append(e.TaskRestarts, userRestartRow("running", checker.ControlStartSent))
	for i := 1; i < maxTaskRestarts; i++ {
		e.TaskRestarts = append(e.TaskRestarts, userRestartRow(fmt.Sprintf("done-%d", i), checker.ControlCompleted))
	}
	next, ok := makeTaskRestartRoom(e, true)
	if !ok || len(next.TaskRestarts) != maxTaskRestarts-1 {
		t.Fatalf("room = %v with %d rows", ok, len(next.TaskRestarts))
	}
	if next.TaskRestarts[0].Operation() != "running" || next.TaskRestarts[1].Operation() != "done-2" {
		t.Fatalf("kept %s, %s", next.TaskRestarts[0].Operation(), next.TaskRestarts[1].Operation())
	}
	if e.TaskRestarts[1].Operation() != "done-1" {
		t.Fatal("room changed the old array")
	}
	for i := range e.TaskRestarts {
		e.TaskRestarts[i].Control = nil
	}
	if _, ok := makeTaskRestartRoom(e, true); ok {
		t.Fatal("a list full of restarts still running made room")
	}
}
