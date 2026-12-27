// SPDX-License-Identifier: Apache-2.0

package deployment

import "testing"

func TestHeldRetirementNodeUntilAnOriginalIsClosed(t *testing.T) {
	x := runningReplacementFixture(t)
	if _, ok := x.a.Retirement(); !ok {
		t.Fatal("no open wave")
	}
	paused := func(n string) bool { return n == srvA }
	if got := x.a.HeldRetirementNode("", paused); got != srvA {
		t.Fatalf("a wave with nothing stopped is not held: %q", got)
	}
	x.a.d.Retirement.Targets[0].Closed = true
	if got := x.a.HeldRetirementNode("", paused); got != "" {
		t.Fatalf("a wave with a stopped original is still held by %q", got)
	}
	if got := x.a.HeldRetirementNode(srvA, paused); got != srvA {
		t.Fatalf("a paused server does not hold its own originals: %q", got)
	}
}
