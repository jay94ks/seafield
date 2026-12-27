// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/ingress"
)

func TestDrainedBy(t *testing.T) {
	ask := []ingress.BackendAsk{{Task: "t"}}
	busy, done, deaf := [32]byte{1}, [32]byte{2}, [32]byte{3}
	waiting := gatewayWait{busy: ask, done: ask, deaf: ask}
	heard := map[[32]byte]time.Time{}
	answers := map[[32]byte][]ingress.BackendLoad{
		busy: {{Applied: true, Requests: 1}},
		done: {{Applied: true, Realtime: 3}},
	}
	begun := time.Now()
	at := func(d time.Duration) [][32]byte {
		return drainedBy(waiting, answers, heard, begun, begun.Add(d))
	}
	if silent := at(time.Second); len(silent) != 0 || len(waiting) != 2 {
		t.Fatal(silent, len(waiting))
	}
	if silent := at(pauseAnswer); len(silent) != 1 || silent[0] != deaf || len(waiting) != 1 {
		t.Fatal(silent, len(waiting))
	}
	// One lost answer late in the wait does not end it: the silence counts
	// from the last answer.
	answered := answers[busy]
	delete(answers, busy)
	if silent := at(2 * time.Minute); len(silent) != 1 || silent[0] != busy {
		t.Fatal("not dropped after a long silence", silent)
	}
	waiting[busy] = ask
	answers[busy] = answered
	at(2 * time.Minute)
	delete(answers, busy)
	if silent := at(2*time.Minute + time.Second); len(silent) != 0 {
		t.Fatal(silent)
	}
	answers[busy] = []ingress.BackendLoad{{Applied: true}}
	if at(2*time.Minute + 2*time.Second); len(waiting) != 0 {
		t.Fatal(len(waiting))
	}
}

func TestCopiedTasks(t *testing.T) {
	ask := []ingress.BackendAsk{{Task: "t"}}
	one, two := [32]byte{1}, [32]byte{2}
	waiting := gatewayWait{one: ask, two: ask}
	yes, no := []ingress.BackendLoad{{Carried: true, Another: true}}, []ingress.BackendLoad{{Carried: true}}
	for _, c := range []struct {
		answers map[[32]byte][]ingress.BackendLoad
		copied  bool
	}{
		{map[[32]byte][]ingress.BackendLoad{one: yes, two: yes}, true},
		{map[[32]byte][]ingress.BackendLoad{one: yes, two: {{Applied: true}}}, true},
		{map[[32]byte][]ingress.BackendLoad{one: yes, two: no}, false},
		{map[[32]byte][]ingress.BackendLoad{one: yes}, false},
	} {
		if copiedTasks(waiting, c.answers)["t"] != c.copied {
			t.Fatal(c.answers)
		}
	}
}
