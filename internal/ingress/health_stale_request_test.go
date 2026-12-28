// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"testing"
	"time"
)

// A request that fails between the return of a target's owner and the next
// check is retried soon as well.
func TestStaleThenAFailedRequest(t *testing.T) {
	h, user, now := &healthHub{}, &instance{}, time.Now()
	const key, wait, interval = "http://a", 3 * time.Minute, time.Second
	h.round(key, user, wait, interval, now, now)
	h.done(key, true, now)
	now = now.Add(time.Hour)
	h.round(key, user, wait, interval, now, now)
	h.restarting(key, now)
	h.stale(key)
	h.down(key, now.Add(300*time.Millisecond))
	if _, recheck, _ := h.state(key); recheck.Sub(now) > 10*time.Second {
		t.Fatal("the next check is only after ", recheck.Sub(now))
	}
}
