// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"testing"
	"time"
)

// A target that a request took down is checked at once when its node is back,
// also while its backend is still suspended (checkDown leaves that one out),
// and again at the interval until it answers. A healthy one keeps its verdict.
func TestReturnedNodeRechecksATargetTakenDownByARequest(t *testing.T) {
	const wait, interval = 3 * time.Minute, time.Second
	var h healthHub
	user, now := &instance{}, time.Now()
	round := func(at time.Time) bool {
		_, check := h.round("k", user, wait, interval, time.Time{}, at)
		return check
	}
	if !round(now) {
		t.Fatal("a new target was not checked")
	}
	h.done("k", true, now)
	h.restarting("k", now)
	if round(now.Add(time.Second)) {
		t.Fatal("a healthy target was checked again")
	}
	now = now.Add(2 * wait) // past its start
	h.done("k", true, now)
	h.down("k", now)
	now = now.Add(28 * time.Second)
	if round(now) {
		t.Fatal("checked before the wait ended and before the node was back")
	}
	h.restarting("k", now)
	for range 3 {
		if !round(now) {
			t.Fatal("not checked after the node came back")
		}
		h.done("k", false, now)
		now = now.Add(interval)
	}
	if !round(now) {
		t.Fatal("no further check")
	}
	if r := h.done("k", true, now); !r.healthy || round(now.Add(wait)) {
		t.Fatal("not settled after it answered")
	}
}
