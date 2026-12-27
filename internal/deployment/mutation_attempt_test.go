// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

// A removal that was never refused stores no attempt fields and keeps its
// request ID; the counts of one that was live in the record itself.
func TestMutationAttemptStorage(t *testing.T) {
	plain, err := json.Marshal(Mutation{Command: state.Command{RequestID: "op/key"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"Attempt", "Tries", "LastRefused"} {
		if strings.Contains(string(plain), field) {
			t.Fatal("stored for a first command:", field)
		}
	}
	if !(Mutation{Command: state.Command{RequestID: "op/key"}}).is(state.Command{RequestID: "op/key"}) {
		t.Fatal("a first command is no longer the removal's command")
	}
	raw, _ := json.Marshal(Mutation{Attempt: 2, Tries: 1, LastRefused: state.ConditionFailed})
	var back Mutation
	if err := json.Unmarshal(raw, &back); err != nil || back.Attempt != 2 || back.Tries != 1 || back.LastRefused != state.ConditionFailed {
		t.Fatal(back, err)
	}
}

// The number only names the request ID, so it must never run out: a removal
// that cannot be made again would keep the app's name locked.
func TestMutationAttemptPastAByte(t *testing.T) {
	m, err := newMutation(state.Command{RequestID: "op/key~255"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	m.Attempt = 255
	next, err := m.again(2)
	if err != nil || next.Attempt != 256 || next.Command.RequestID != "op/key~256" {
		t.Fatal(next.Attempt, next.Command.RequestID, err)
	}
}
