// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// A refused step command names the check that refuses it, and the replay
// leaves the live state exactly as it was.
func TestExplainStepCommandNamesTheRefusalAndLeavesTheStateAlone(t *testing.T) {
	s, err := state.New("admin")
	if err != nil {
		t.Fatal(err)
	}
	r := &Runtime{controlPolicy: control.Policy{Cluster: [32]byte{1}}}
	key := "ingress/app/tenant/gw/http"
	cmd := state.Command{Actor: "admin", RequestID: "step", Key: key, Value: "x", Epoch: 1, Kind: state.Mutate}
	index := s.Index()
	why := r.explainStepCommand(s, cmd)
	if why == "" || why == "NONE" {
		t.Fatalf("a refused command was explained as %q", why)
	}
	if s.Index() != index || s.Object(key).Present {
		t.Fatalf("the replay changed the state: index %d, object %+v", s.Index(), s.Object(key))
	}
	if again := r.explainStepCommand(s, cmd); again != why {
		t.Fatalf("the replay is not repeatable: %q then %q", why, again)
	}
}

func TestNoteOnceIsBounded(t *testing.T) {
	r := &Runtime{}
	if !r.noteOnce("a") || r.noteOnce("a") {
		t.Fatal("a key is new once")
	}
	for i := 0; i < 5000; i++ {
		r.noteOnce(string(rune('A'+i%50)) + string(rune(i)))
	}
	if len(r.appWaits) > 4096 {
		t.Fatalf("the memo grew to %d", len(r.appWaits))
	}
}
