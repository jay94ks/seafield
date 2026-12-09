// SPDX-License-Identifier: Apache-2.0

package cluster

import "testing"

// A clean stop snapshots at the applied position, so the next start
// restores it and replays no log suffix (lab 2026-12-06: a CPU-limited
// node took 24s replaying 101 entries and refused peers meanwhile).
func TestCleanStopLeavesNoSuffixToReplay(t *testing.T) {
	f := newControlBoundary(t)
	command := f.enroll()
	f.call(command)
	f.close()
	f.start()
	if n := f.engine.fsm.replay.applied; n != 0 {
		t.Fatal("restart after a clean stop replayed log entries:", n)
	}
	if !f.engine.fsm.replay.restoreEnd.After(f.engine.fsm.replay.opened) {
		t.Fatal("restart did not restore the stop snapshot")
	}
}
