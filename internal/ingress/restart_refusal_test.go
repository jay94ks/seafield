// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"testing"
	"time"
)

// A backend that goes on refusing keeps the time it began, so the hold ends
// for later requests too; an answer or a quiet spell starts it again.
func TestRefusalHoldIsNotRestartedByLaterRequests(t *testing.T) {
	i := &instance{}
	b := BackendLease{Backend: "server"}
	start := time.Now()
	for at := time.Duration(0); at <= 2*restartHold; at += restartHold / 2 {
		if got := i.refusingSince(b, start.Add(at)); !got.Equal(start) {
			t.Fatalf("after %v it began %v later", at, got.Sub(start))
		}
	}
	later := start.Add(4 * restartHold)
	if got := i.refusingSince(b, later); !got.Equal(later) {
		t.Fatal("a quiet spell did not start it again")
	}
	i.answered(b)
	if got := i.refusingSince(b, later.Add(time.Second)); !got.Equal(later.Add(time.Second)) {
		t.Fatal("an answer did not start it again")
	}
}
