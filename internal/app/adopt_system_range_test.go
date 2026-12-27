// SPDX-License-Identifier: Apache-2.0

package app

import (
	"net/netip"
	"slices"
	"testing"
)

// Only another bridge's address inside a candidate /24 takes it.
func TestTakenPools(t *testing.T) {
	p := netip.MustParsePrefix
	pools := []netip.Prefix{p("10.254.239.0/24"), p("10.254.238.0/24")}
	bridges := map[string][]netip.Prefix{
		"mine": {p("10.254.239.1/24")},
		"old":  {p("10.254.1.1/24")},
		"wide": {p("10.254.238.9/16")},
	}
	got := takenPools(pools, bridges, map[string]bool{"mine": true})
	// A wide prefix is reported once, with the first candidate it covers.
	if !slices.Equal(got, []string{"10.254.239.0/24 (bridge wide, 10.254.238.9/16)"}) {
		t.Fatal(got)
	}
}
