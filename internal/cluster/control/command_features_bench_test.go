// SPDX-License-Identifier: Apache-2.0

package control

import (
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

// BenchmarkLookupOperationResultNewDeploy is what every new deploy pays for
// the receipt lookup before it submits.
func BenchmarkLookupOperationResultNewDeploy(b *testing.B) {
	p := Policy{}
	op := UserOperation{Change: Change{Action: "begin-app"}}
	cmd := state.Command{Kind: state.Module, Key: AppsKey, Actor: "user/x", RequestID: "new"}
	for i := 0; i < b.N; i++ {
		if _, ok := p.LookupOperationResult(state.State{}, op, cmd); ok {
			b.Fatal("found")
		}
	}
}
