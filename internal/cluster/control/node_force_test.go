// SPDX-License-Identifier: Apache-2.0

package control

import "testing"

// The probe is stamped by a voter's clock and the request by the CLI
// computer's: a signing time a few seconds before the probe's finish is the
// same moment, not a stale record.
func TestForceProbeFreshnessUsesTheClockSkewWindow(t *testing.T) {
	const skew = 60
	for _, c := range []struct {
		name         string
		at, finished int64
		ok           bool
	}{
		{"same second", 1000, 1000, true},
		{"cli clock 2s behind", 998, 1000, true},
		{"cli clock at the window", 940, 1000, true},
		{"cli clock beyond the window", 939, 1000, false},
		{"signed 20s after the probe", 1020, 1000, true},
		{"probe too old", 1061, 1000, false},
	} {
		if got := forceProbeFresh(c.at, c.finished, skew); got != c.ok {
			t.Errorf("%s: %v, want %v", c.name, got, c.ok)
		}
	}
	if forceProbeFresh(1031, 1000, 5) {
		t.Error("with a 5s window a probe is still usable for 30s only")
	}
}
