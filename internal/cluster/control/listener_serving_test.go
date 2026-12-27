// SPDX-License-Identifier: Apache-2.0

package control

import (
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// A committed listener answers for its step only until the step's own command
// is sent, whether it was kept or is held for a later wave.
func TestListenerServingEndsWhenTheStepSendsItsCommand(t *testing.T) {
	claim := &deployment.Claim{}
	for name, stage := range map[string]deployment.StageRecord{
		"kept": {Key: "k", Kept: claim},
		"held": {Key: "k", Previous: claim},
	} {
		if _, ok := listenerServing(stage); !ok {
			t.Errorf("%s: the committed listener does not answer before the command", name)
		}
		stage.Command = &state.Command{}
		if _, ok := listenerServing(stage); ok {
			t.Errorf("%s: the committed listener still answers after the command", name)
		}
	}
}
