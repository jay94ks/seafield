// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"testing"
	"time"
)

// A check that passes right after a server came back does not end the time in
// which a failure is retried at the check interval: a request sent over the
// old connection can still fail after it.
func TestReturnedServerStaysStartingAfterAGoodCheck(t *testing.T) {
	h, user, now := &healthHub{}, &instance{}, time.Now()
	const key, wait, interval = "http://a", 3 * time.Minute, time.Second
	h.round(key, user, wait, interval, now, now)
	h.done(key, true, now)
	now = now.Add(time.Hour)
	h.round(key, user, wait, interval, now, now)
	h.restarting(key, now)
	h.stale(key)
	h.round(key, user, wait, interval, now, now)
	h.done(key, true, now.Add(500*time.Millisecond))
	h.down(key, now.Add(900*time.Millisecond))
	if _, recheck, _ := h.state(key); recheck.Sub(now) > 10*time.Second {
		t.Fatal("the next check is only after ", recheck.Sub(now))
	}
}
