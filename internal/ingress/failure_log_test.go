// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"testing"
	"time"
)

// Per-request failure lines are paced: a burst per minute, then the
// suppressed count rides on the next line.
func TestFailureLogPaces(t *testing.T) {
	var l failureLog
	now := time.Unix(1000, 0)
	for n := range failureLogBurst {
		if ok, note := l.allow(now); !ok || note != "" {
			t.Fatal("burst line refused", n, note)
		}
	}
	for range 5 {
		if ok, _ := l.allow(now.Add(time.Second)); ok {
			t.Fatal("line past the burst")
		}
	}
	ok, note := l.allow(now.Add(time.Minute))
	if !ok || note != " (5 earlier failures not logged)" {
		t.Fatal("next window", ok, note)
	}
}
