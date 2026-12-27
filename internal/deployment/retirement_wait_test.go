// SPDX-License-Identifier: Apache-2.0

package deployment

import "testing"

// A retirement waits only when nothing can move: an original that can, later
// in the order than one a listener still has to drain, ends the wait.
func TestRetirementWaitIgnoresADrainWhileAnotherTargetCanMove(t *testing.T) {
	drained := Claim{Step: Step{Key: "web", Kind: "task"}}
	free := Claim{Step: Step{Key: "db", Kind: "task"}}
	listener := Claim{Step: Step{Key: "listener", Kind: "ingress", Identity: []string{"web"}}}
	for name, order := range map[string][]retirementTarget{
		"drain first": {{Original: drained, Superseded: true}, {Original: free}},
		"drain last":  {{Original: free}, {Original: drained, Superseded: true}},
	} {
		a := Inventory{}
		a.d.Claims = []Claim{drained, free, listener}
		a.d.Retirement = &retirementRecord{KeepExecution: true, Targets: order}
		if why := a.RetirementWait(); why != "" {
			t.Fatal(name, "waits with a target that can move:", why)
		}
		a.d.Retirement.Targets = []retirementTarget{{Original: drained, Superseded: true}}
		if why := a.RetirementWait(); why != "web: "+blockDrain {
			t.Fatal(name, why)
		}
	}
}
