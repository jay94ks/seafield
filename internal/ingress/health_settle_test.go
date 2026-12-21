// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"testing"
	"time"
)

// 0.1.2.45 on vps-1 (2026-12-22): the path to the web node opened, a health
// check found the backend up, then the first request failed to dial while
// the node was still settling, and the backend sat down for the whole
// 3-minute wait. A failure right after a path change retries at the check
// interval instead; one long after it keeps the plain rule.
func TestHealthDownRightAfterAPathChangeRetriesAtTheInterval(t *testing.T) {
	const wait, interval = 3 * time.Minute, 2 * time.Second
	var h healthHub
	user := &instance{}
	now := time.Unix(1000, 0)
	if _, check := h.round("k", user, wait, interval, time.Time{}, now); !check {
		t.Fatal("first round does not check")
	}
	h.done("k", true, now) // seen healthy: not "starting" by itself

	// The path to node n1 opened a moment ago (nothing was down yet).
	h.unsettle("n1", now, now.Add(wait))

	now = now.Add(45 * time.Second)
	h.round("k", user, wait, interval, time.Time{}, now)
	if _, settling := h.down("k", "n1", now); !settling {
		t.Fatal("a failure inside the settling window is not reported as settling")
	}
	if _, recheck, _ := h.state("k"); !recheck.Equal(now.Add(interval)) {
		t.Fatalf("recheck %v after the failure, want the interval %v", recheck.Sub(now), interval)
	}
	// Still unreachable at the retry: retried again, not parked for a wait.
	now = now.Add(interval)
	h.round("k", user, wait, interval, time.Time{}, now)
	h.done("k", false, now)
	if _, recheck, _ := h.state("k"); !recheck.Equal(now.Add(interval)) {
		t.Fatal("the retry stopped inside the window", recheck.Sub(now))
	}
	// Reachable at the next retry: back up, nothing left scheduled.
	now = now.Add(interval)
	h.round("k", user, wait, interval, time.Time{}, now)
	h.done("k", true, now)
	if r, ok := h.latest("k"); !ok || !r.healthy {
		t.Fatal("the target did not come back")
	}

	// Another node's path did not change: its failure keeps the plain wait.
	h2 := healthHub{}
	now = time.Unix(5000, 0)
	h2.round("k", user, wait, interval, time.Time{}, now)
	h2.done("k", true, now)
	h2.unsettle("n1", now, now.Add(wait))
	h2.round("k", user, wait, interval, time.Time{}, now)
	if _, settling := h2.down("k", "n2", now); settling {
		t.Fatal("a failure on a node whose path did not change was treated as settling")
	}
	if _, recheck, _ := h2.state("k"); !recheck.Equal(now.Add(wait)) {
		t.Fatal("plain rule: one wait", recheck.Sub(now))
	}

	// After the window the plain rule is back.
	h3 := healthHub{}
	now = time.Unix(9000, 0)
	h3.round("k", user, wait, interval, time.Time{}, now)
	h3.done("k", true, now)
	h3.unsettle("n1", now, now.Add(wait))
	now = now.Add(wait + time.Second)
	h3.round("k", user, wait, interval, time.Time{}, now)
	if _, settling := h3.down("k", "n1", now); settling {
		t.Fatal("a failure after the window was treated as settling")
	}
	if _, recheck, _ := h3.state("k"); !recheck.Equal(now.Add(wait)) {
		t.Fatal("plain rule after the window: one wait", recheck.Sub(now))
	}
}

// The settling mark is bounded: entries that ran out are dropped and an
// empty node or an empty window marks nothing.
func TestHealthUnsettleIsBounded(t *testing.T) {
	var h healthHub
	now := time.Unix(1000, 0)
	h.unsettle("", now, now.Add(time.Minute))
	h.unsettle("n", now, now)
	if len(h.settle) != 0 {
		t.Fatal("marked nothing for an empty node or window", h.settle)
	}
	for i := range 50 {
		h.unsettle(string(rune('a'+i)), now, now.Add(time.Second))
	}
	h.unsettle("z", now.Add(time.Minute), now.Add(2*time.Minute))
	if len(h.settle) != 1 {
		t.Fatalf("expired marks kept: %d", len(h.settle))
	}
}
