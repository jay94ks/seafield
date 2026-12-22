// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"encoding/json"
	"testing"
)

// The diff names the resource settings a change touches, and says when the
// container is replaced because one was removed.
func TestResourceChangeReasons(t *testing.T) {
	task := func(limit, reservation, cpus string) (GoalCommand, Step) {
		raw, _ := json.Marshal(ComposeService{Image: "i", Memory: limit, MemoryReservation: reservation, CPUs: cpus})
		return GoalCommand{Kind: "task", Config: raw}, Step{Kind: "task", Goal: raw}
	}
	before, _ := task("134217728", "33554432", "")
	_, after := task("134217728", "67108864", "")
	if got := resourceChangeText(before, after); got != "mem_reservation 32.0 MiB → 64.0 MiB" {
		t.Fatal("reservation change not named:", got)
	}
	_, both := task("268435456", "67108864", "2")
	if got := resourceChangeText(before, both); got != "mem_limit 128.0 MiB → 256.0 MiB, mem_reservation 32.0 MiB → 64.0 MiB, cpus none → 2" {
		t.Fatal("changes not named:", got)
	}
	if got := resourceChangeText(before, Step{Kind: "task", Goal: before.Config}); got != "" {
		t.Fatal("nothing changed but the diff names something:", got)
	}
	_, removed := task("134217728", "", "")
	if !taskLiftsSetting(before, removed) || taskSettingsOnly(before, removed) {
		t.Fatal("removing the reservation is not a replacement")
	}
	if taskLiftsSetting(before, after) {
		t.Fatal("changing the reservation counted as lifting it")
	}
}
