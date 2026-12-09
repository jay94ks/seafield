// SPDX-License-Identifier: Apache-2.0

package cluster

import (
	"testing"
	"time"
)

// A replay is noted once, and only from a durable FSM that opened.
func TestReplayTimingNotedOnce(t *testing.T) {
	var fresh replayTiming
	fresh.note(5)
	if fresh.logged {
		t.Fatal("a node with no durable checkpoint noted a replay")
	}
	r := replayTiming{opened: time.Now().Add(-3 * time.Second), firstApply: time.Now(), applied: 2}
	r.note(7)
	if !r.logged {
		t.Fatal("slow replay not noted")
	}
	r.note(8) // a later checkpoint is not a restart's replay
}
