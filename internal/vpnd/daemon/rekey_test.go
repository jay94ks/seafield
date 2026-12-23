// SPDX-License-Identifier: Apache-2.0

package daemon

import (
	"testing"
	"time"
)

// A handshake is reported again only when the user did not just rekey: one
// that comes sooner than a session in use rekeys (the client started over,
// possibly at another entrance), or after the session expired.
func TestOnlyANewSessionIsReportedAgain(t *testing.T) {
	t0 := time.Unix(1000, 0)
	for _, c := range []struct {
		gap    time.Duration
		rekey  bool
		reason string
	}{
		{10 * time.Second, false, "started over soon after"},
		{119 * time.Second, false, "just before the rekey time"},
		{120 * time.Second, true, "the rekey time"},
		{150 * time.Second, true, "a rekey of a session that idled a little"},
		{179 * time.Second, true, "just before the session expired"},
		{180 * time.Second, false, "after the session expired"},
		{time.Hour, false, "much later"},
	} {
		if got := normalRekey(t0, t0.Add(c.gap)); got != c.rekey {
			t.Errorf("%s (%s): normalRekey = %v, want %v", c.reason, c.gap, got, c.rekey)
		}
	}
}
