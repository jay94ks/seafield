// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// The owner of a Bridge key is found even when apps that do not own it come
// first: only the owning app's applied stage needs an observation.
func TestBridgeObservableSkipsNonOwnersAndFresh(t *testing.T) {
	never := func(deployment.Observation, uint64) bool { return false }
	always := func(deployment.Observation, uint64) bool { return true }
	cmd := &state.Command{}
	applied := &state.Result{Code: state.Applied}
	stages := []struct {
		stage deployment.StageRecord
		ok    bool
	}{
		{deployment.StageRecord{}, false},            // not this app's key
		{deployment.StageRecord{Command: cmd}, true}, // no result yet
		{deployment.StageRecord{Command: cmd, Result: applied, Observation: &deployment.Observation{Native: "n", Generation: 1, Revision: 2, Applied: true}}, true}, // fresh
		{deployment.StageRecord{Command: cmd, Result: applied}, true}, // owner, never observed
	}
	var found []int
	for i, s := range stages {
		if bridgeObservable(s.stage, s.ok, "n", 1, 2, 10, always) {
			found = append(found, i)
		}
	}
	if len(found) != 1 || found[0] != 3 {
		t.Fatalf("with fresh renewal only the unobserved owner needs one, got %v", found)
	}
	if !bridgeObservable(stages[2].stage, true, "n", 1, 2, 10, never) {
		t.Fatal("a stale renewal needs a new observation")
	}
}
