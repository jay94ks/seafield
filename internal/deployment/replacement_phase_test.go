// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"flag"
	"fmt"
	"os"
	"sort"
	"sync"
	"testing"
)

// TestMain records the replacement phase changes the package's tests take
// and, on a full run, fails when an allowed change was never exercised: a
// new edge in replacementPhaseEdges needs a test that drives it.
func TestMain(m *testing.M) {
	flag.Parse()
	replacementPhaseSeen = &sync.Map{}
	code := m.Run()
	if code == 0 && flag.Lookup("test.run").Value.String() == "" && !testing.Short() {
		var missing []string
		for edge := range replacementPhaseEdges {
			if _, ok := replacementPhaseSeen.Load(edge); !ok {
				missing = append(missing, fmt.Sprintf("%q -> %q", edge[0], edge[1]))
			}
		}
		if len(missing) != 0 {
			sort.Strings(missing)
			fmt.Fprintln(os.Stderr, "replacement phase changes no test drives:", missing)
			code = 1
		}
	}
	os.Exit(code)
}

func TestReplacementPhaseTable(t *testing.T) {
	plain := ReplacementPlan{Waves: []ReplacementWave{{Node: "a"}, {Node: "b"}}}
	surge := ReplacementPlan{Waves: []ReplacementWave{{Node: "a", Surge: true}}}
	closing := ReplacementPlan{LineClose: true, Waves: []ReplacementWave{{Node: "a"}, {Close: true}}}
	cases := []struct {
		plan     ReplacementPlan
		wave     int
		from, to string
		allowed  bool
		why      string
	}{
		{plain, 0, "", phaseRetiring, true, "start"},
		{plain, 0, "", phaseSurging, false, "surging needs a Surge wave"},
		{surge, 0, "", phaseSurging, true, "start a Surge wave"},
		{plain, 0, phaseRetiring, phaseApplying, true, "originals closed"},
		{plain, 0, phaseRetiring, phaseComplete, false, "skips applying"},
		{plain, 0, phaseApplying, phaseComplete, false, "complete before the last wave"},
		{plain, 1, phaseApplying, phaseComplete, true, "last wave"},
		{plain, 0, phaseSurging, phaseRetiring, true, "table allows; plan check is on the stored wave"},
		{plain, 0, phaseApplying, phaseApplying, false, "no self change"},
		{plain, 1, phaseComplete, phaseRetiring, false, "complete is final"},
		{surge, 0, phaseApplying, phaseSurging, true, "next wave surges"},
		{plain, 5, "", phaseRetiring, false, "wave out of the plan"},
		{closing, 1, phaseApplying, phaseSurging, true, "the Close wave applies first"},
		{closing, 1, phaseSurging, phaseRetiring, true, "then closes"},
		{closing, 0, phaseApplying, phaseSurging, false, "a stop wave does not surge"},
	}
	saved := replacementPhaseSeen
	replacementPhaseSeen = nil
	defer func() { replacementPhaseSeen = saved }()
	for _, c := range cases {
		r := &replacementExecution{Plan: c.plan, Wave: c.wave, Phase: c.from}
		err := r.enter(c.to)
		if (err == nil) != c.allowed {
			t.Fatalf("%s: %q -> %q: %v", c.why, c.from, c.to, err)
		}
		if err != nil && r.Phase != c.from {
			t.Fatalf("%s: refused change moved the phase to %q", c.why, r.Phase)
		}
	}
}
