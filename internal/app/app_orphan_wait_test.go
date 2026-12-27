// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"

	"github.com/jay94ks/seafield/internal/network"
)

func TestATaskWaitsForTheLeftAddressItsNextGenerationNeeds(t *testing.T) {
	const key = "workload/task/t/a/web"
	rows := []network.Allocation{{Endpoint: key + "/lan/0", Generation: 7}}
	full := func(string) bool { return false }
	room := func(string) bool { return true }
	for name, test := range map[string]struct {
		key   string
		taken bool
		room  func(string) bool
		waits bool
	}{
		"a takeover that abandoned one":           {key, true, room, true},
		"both slots full with nothing abandoned":  {key, false, full, true},
		"a slot is free and nothing is abandoned": {key, false, room, false},
		"another Task": {key + "2", true, full, false},
	} {
		if _, waits := blockingOrphan(rows, test.key, test.taken, test.room); waits != test.waits {
			t.Error(name, "waits", waits)
		}
	}
}
