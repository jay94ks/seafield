// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"testing"
	"time"
)

// Each deploy's tags are given up on deployImageGiveUp after their own first
// failure on this server, also when two deploys fail in turn.
func TestDeployImageStallGivesUp(t *testing.T) {
	var s deployImageStall
	start := time.Unix(1000, 0)
	no := errors.New("refused")
	for d := time.Duration(0); d < deployImageGiveUp-time.Minute; d += time.Minute {
		if s.giveUp("one", start.Add(d), no) || s.giveUp("two", start.Add(d+30*time.Second), no) {
			t.Fatal("gave up early")
		}
	}
	if !s.giveUp("one", start.Add(deployImageGiveUp), no) {
		t.Fatal("did not give up on one")
	}
	if s.giveUp("two", start.Add(deployImageGiveUp), no) || !s.giveUp("two", start.Add(deployImageGiveUp+30*time.Second), no) {
		t.Fatal("two does not count from its own failure")
	}
	// A deploy that no longer waits is forgotten.
	s.next([]string{"two"})
	if len(s.waits) != 1 || s.giveUp("one", start.Add(2*deployImageGiveUp), no) {
		t.Fatal("one was kept", s.waits)
	}
}

// The waiting deploy whose last try is oldest goes next, so one whose registry
// never answers does not keep the others waiting.
func TestDeployImageTurns(t *testing.T) {
	var s deployImageStall
	ops := []string{"silent", "good"}
	try := func(at int64) string {
		op := s.next(ops)
		s.set(op, func(w *deployImageWait) { w.tried = time.Unix(at, 0) })
		return op
	}
	if a, b, c := try(1), try(2), try(3); a != "silent" || b != "good" || c != "silent" {
		t.Fatal(a, b, c)
	}
}
