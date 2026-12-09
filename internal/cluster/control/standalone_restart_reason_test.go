// SPDX-License-Identifier: Apache-2.0

package control

import "testing"

func TestStandaloneRestartReasonFollowsLastState(t *testing.T) {
	fixed := func(restart, desired string) StandaloneMetadata {
		return StandaloneMetadata{Lifetime: "fixed", Desired: desired, Restart: restart}
	}
	for _, c := range []struct {
		m      StandaloneMetadata
		reason string
		want   bool
	}{
		{fixed("no", "running"), "", false},
		{fixed("no", "running"), "engine-stopped", true},
		{fixed("on-failure", "running"), "", true},
		{fixed("on-failure", "running"), "engine-stopped", true},
		{fixed("always", "running"), "", true},
		{fixed("no", "stopped"), "engine-stopped", false}, // stopped by a user stays stopped
		{StandaloneMetadata{Lifetime: "temp", Desired: "running", Restart: "no"}, "engine-stopped", false},
		{fixed("no", "running"), "exited", false},
	} {
		if got := standaloneRestartAllowed(c.m, StandalonePolicyReport{Action: "restart", Reason: c.reason}); got != c.want {
			t.Errorf("%+v reason %q: got %v", c.m, c.reason, got)
		}
	}
}
