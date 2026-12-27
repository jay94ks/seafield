// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/ed25519"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

// The facts a target's server judges a connect question by come from its own
// state, whatever the asker says, and reading them changes nothing.
func TestExitConnectFactsAreReadFromTheState(t *testing.T) {
	f, app := beginImageReplacement(t)
	x := newAppScenario(t, f, app)
	x.run()
	_, _, e := x.view()
	var key string
	for _, step := range e.Steps() {
		if step.Kind == "task" && strings.HasPrefix(step.Key, "workload/task/tenant/"+app+"/") {
			key = step.Key
			break
		}
	}
	object := f.s.Object(key)
	if !object.Present {
		t.Fatal("no task", key)
	}
	owner := [32]byte(f.node.Public().(ed25519.PublicKey))
	task := ExitTask{key, object.Generation}
	before, err := state.Encode(f.s)
	if err != nil {
		t.Fatal(err)
	}
	facts := func(asker, self [32]byte, ended, target ExitTask) ExitConnectFacts {
		t.Helper()
		got, err := f.p.ExitConnectFacts(f.s, asker, self, ended, target, 0)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	got := facts(owner, owner, task, task)
	if !got.SameTenant || !got.AskerHoldsEnded || !got.EndedCurrent || !got.Shared || !got.TargetHere || !got.TargetCurrent || got.TargetRevision != object.Revision || got.ExitCheck || got.Capability {
		t.Fatalf("%+v", got)
	}
	other := [32]byte{9}
	if facts(other, owner, task, task).AskerHoldsEnded {
		t.Fatal("another server asked for the ended Task")
	}
	if facts(owner, other, task, task).TargetHere {
		t.Fatal("answered for a Task of another server")
	}
	old := ExitTask{key, object.Generation - 1}
	if facts(owner, owner, old, task).EndedCurrent || facts(owner, owner, task, old).TargetCurrent {
		t.Fatal("an old generation is current")
	}
	parts := strings.Split(key, "/")
	change := func(i int, value string) ExitTask {
		p := slices.Clone(parts)
		p[i] = value
		return ExitTask{strings.Join(p, "/"), object.Generation}
	}
	if facts(owner, owner, task, change(2, "stranger")).SameTenant {
		t.Fatal("another tenant")
	}
	if facts(owner, owner, task, change(3, "absent")).Shared {
		t.Fatal("a network shared with an app that is not there")
	}
	after, err := state.Encode(f.s)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("reading changed the state", err)
	}
}
