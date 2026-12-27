// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	contract "github.com/jay94ks/seafield/lifecycle/v1"
)

func TestExitAnswerBecomesTheStart(t *testing.T) {
	denied := exitAnswer{Answer: exitWait, Interval: time.Minute}
	denied.Seen.Denied = "no shared network"
	for name, test := range map[string]struct {
		answer  exitAnswer
		exposed bool
		kind    startAnswerKind
		why     string
		again   int64
		over    bool
	}{
		"ready":                  {answer: exitAnswer{Answer: exitReady}, kind: startReady},
		"wait at its interval":   {answer: exitAnswer{Answer: exitWait, Interval: time.Minute}, kind: startWait, why: "says wait", again: 160},
		"wait is never tighter":  {answer: exitAnswer{Answer: exitWait, Interval: time.Second}, kind: startWait, why: "says wait", again: 105},
		"a refused question":     {answer: denied, kind: startWait, why: "no shared network", again: 160},
		"stop, nothing needs it": {answer: exitAnswer{Answer: exitStop}, kind: startStop, why: "stopped by its exit check"},
		"stop, something does":   {answer: exitAnswer{Answer: exitStop}, exposed: true, kind: startStop, why: "stopped by", over: true},
		"no answer in time":      {answer: exitAnswer{Answer: exitNone, Reason: exitTimeout}, kind: startReady, why: exitTimeout},
		"a script that failed":   {answer: exitAnswer{Answer: exitNone, Reason: exitError}, kind: startReady, why: exitError},
	} {
		got := exitStartOf(test.answer, test.exposed, 100)
		if got.Kind != test.kind || !strings.Contains(got.Why, test.why) || got.Again != test.again || got.HandOver != test.over {
			t.Error(name, got)
		}
	}
}

func TestStopKeepsItStoppedAndHandsOverOnlyWhatIsNeeded(t *testing.T) {
	for _, needed := range []bool{false, true} {
		row, v := judgeStartTry(nil, endedSeen(100, 1), 200)
		if !v.Start {
			t.Fatal("not tried")
		}
		start, _, _, _ := applyStartAnswer(row, exitStartOf(exitAnswer{Answer: exitStop}, needed, 200), "task", 200)
		if start || !row.Kept || (row.HandedOver != 0) != needed || row.Tries != 0 {
			t.Fatal(needed, start, row)
		}
	}
}

// The script is asked no sooner than its interval, again not after it said
// ready, and a start waits while it runs.
func TestExitAskKeepsItsTimes(t *testing.T) {
	r, asked := &Runtime{}, 0
	var facts contract.ExitFacts
	done := false
	r.exitAskHook = func(_ context.Context, _ string, _, _ uint64, f contract.ExitFacts) (exitAnswer, bool) {
		asked, facts = asked+1, f
		return exitAnswer{Answer: exitReady}, done
	}
	seen := endedSeen(100, 3)
	got := r.exitStartAnswer(context.Background(), control.AppTaskWork{}, seen)
	if got.Kind != startPending || got.Again == 0 || asked != 1 || facts.Code != 3 || facts.UptimeMilli != 1000 || facts.FirstExitAtMilli != 101000 {
		t.Fatal(got, asked, facts)
	}
	done = true
	if got = r.exitStartAnswer(context.Background(), control.AppTaskWork{}, seen); got.Kind != startReady || asked != 2 {
		t.Fatal(got, asked)
	}
}
