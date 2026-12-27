// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
)

// Each thing the target's server judges is refused on its own.
func TestExitConnectIsJudgedByTheTargetServer(t *testing.T) {
	all := control.ExitConnectFacts{AskerHoldsEnded: true, EndedCurrent: true, ExitCheck: true, Capability: true, SameTenant: true, Shared: true, TargetHere: true, TargetCurrent: true}
	if got := judgeExitConnect(all); got != "" {
		t.Fatal(got)
	}
	for want, change := range map[string][]func(*control.ExitConnectFacts){
		exitRefusedTenant:  {func(f *control.ExitConnectFacts) { f.SameTenant = false }},
		exitRefusedAsker:   {func(f *control.ExitConnectFacts) { f.AskerHoldsEnded = false }},
		exitRefusedCheck:   {func(f *control.ExitConnectFacts) { f.ExitCheck = false }},
		exitRefusedPolicy:  {func(f *control.ExitConnectFacts) { f.Capability = false }},
		exitRefusedNetwork: {func(f *control.ExitConnectFacts) { f.Shared = false }},
		exitNotReady: {
			func(f *control.ExitConnectFacts) { f.EndedCurrent = false },
			func(f *control.ExitConnectFacts) { f.TargetCurrent = false },
			func(f *control.ExitConnectFacts) { f.TargetHere = false },
		},
	} {
		for _, c := range change {
			f := all
			c(&f)
			if got := judgeExitConnect(f); got != want {
				t.Fatal(want, got)
			}
		}
	}
}

func TestExitConnectIsBounded(t *testing.T) {
	var c exitConnects
	var leave []func()
	for asker := byte(1); asker <= 4; asker++ {
		for range exitConnectPerAsker {
			done, ok := c.enter([32]byte{asker})
			if !ok {
				t.Fatal("refused", asker)
			}
			leave = append(leave, done)
		}
		if _, ok := c.enter([32]byte{asker}); ok {
			t.Fatal("over the asker's limit")
		}
	}
	if _, ok := c.enter([32]byte{9}); ok {
		t.Fatal("over the server's limit")
	}
	for _, done := range leave {
		done()
	}
	if c.total != 0 || len(c.by) != 0 {
		t.Fatal(c.total, c.by)
	}
}
