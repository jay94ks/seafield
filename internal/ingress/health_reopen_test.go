// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"testing"
	"time"
)

// A server that came back (its path opened again) has its down backends
// starting once more: a failed check retries at the interval for one wait,
// not after the whole wait (Jay 2026-12-03 15:38 KST). The button keeps
// the plain rule.
func TestHealthCheckNowRestartRetriesLikeStarting(t *testing.T) {
	const wait, interval = 3 * time.Minute, 2 * time.Second
	for _, restart := range []bool{true, false} {
		var h healthHub
		user := &instance{}
		now := time.Unix(1000, 0)
		if _, check := h.round("k", user, wait, interval, time.Time{}, now); !check {
			t.Fatal("first round does not check")
		}
		h.done("k", true, now)
		// Later the server went away and a request failed.
		now = now.Add(10 * time.Minute)
		h.round("k", user, wait, interval, time.Time{}, now)
		h.down("k", "", now)
		if _, recheck, _ := h.state("k"); !recheck.Equal(now.Add(wait)) {
			t.Fatal("seen healthy: recheck one wait later", recheck)
		}
		now = now.Add(30 * time.Second)
		if !h.checkNow("k", now, restart) {
			t.Fatal("down target not checked")
		}
		if _, check := h.round("k", user, wait, interval, time.Time{}, now); !check {
			t.Fatal("not checked at once")
		}
		h.done("k", false, now)
		_, recheck, _ := h.state("k")
		switch {
		case restart && !recheck.Equal(now.Add(interval)):
			t.Fatal("restart: retry at the interval", recheck.Sub(now))
		case !restart && !recheck.IsZero():
			t.Fatal("button: failed recheck waits for a request", recheck.Sub(now))
		}
		if !restart {
			continue
		}
		// Retries stop after one wait; then the usual rule.
		now = now.Add(wait)
		h.round("k", user, wait, interval, time.Time{}, now)
		h.done("k", false, now)
		if _, recheck, _ := h.state("k"); !recheck.IsZero() {
			t.Fatal("still retrying past the wait", recheck.Sub(now))
		}
	}
}
