// SPDX-License-Identifier: Apache-2.0

// Package gatetable is the shared shape of a "gate on/off gives the same
// verdict" test. A feature-gated change keeps its old verdict for an entry
// without the feature; it must also give the same verdict with and without
// the gate for every input that does not use the feature. The 0.2.0 cleanup
// folds gates into the regular path: the table is the safety net (the On column
// is what the regular path must keep giving, the Off column what replay of
// old entries must keep giving). Tests that use it are named after the
// incident the feature fixed.
package gatetable

import "testing"

// Case is one input. Run applies it with the gate off or on and returns the
// verdict as a short string (a state.Code name, an error class). Off and On
// are the expected verdicts; for an input that does not use the feature they
// are equal (Same).
type Case struct {
	Name    string
	Off, On string
	Run     func(t *testing.T, gate bool) string
}

// Same is a Case whose verdict must not depend on the gate.
func Same(name, verdict string, run func(t *testing.T, gate bool) string) Case {
	return Case{Name: name, Off: verdict, On: verdict, Run: run}
}

// Check runs every case with the gate off, then on, and names the gate state
// and the case in a failure.
func Check(t *testing.T, cases []Case) {
	t.Helper()
	for _, c := range cases {
		for _, gate := range []bool{false, true} {
			want, state := c.Off, "off"
			if gate {
				want, state = c.On, "on"
			}
			name := c.Name + "/gate-" + state
			t.Run(name, func(t *testing.T) {
				if got := c.Run(t, gate); got != want {
					t.Fatalf("verdict %q, want %q", got, want)
				}
			})
		}
	}
}
