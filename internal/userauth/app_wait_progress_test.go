// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"testing"

	"github.com/jay94ks/seafield/internal/observability"
)

// The numbers of a pull, a total that may still grow, unpacking, and a pull
// that stopped moving.
func TestPullLine(t *testing.T) {
	const mib = 1 << 20
	for _, c := range []struct {
		p    observability.PullProgress
		at   uint64
		want string
	}{
		{observability.PullProgress{}, 0, ""},
		{observability.PullProgress{Bytes: 412 * mib, Total: 980 * mib, Done: 3, Layers: 7, At: 1000}, 2000, "412 of at least 980 MiB, 3 of 7 layers"},
		{observability.PullProgress{Bytes: 412 * mib, Total: 980 * mib, TotalKnown: true, Done: 3, Layers: 7, At: 1000}, 2000, "412 of 980 MiB, 3 of 7 layers"},
		{observability.PullProgress{Bytes: 980 * mib, Total: 980 * mib, TotalKnown: true, Done: 5, Layers: 7, Unpacking: true, At: 1000}, 2000, "downloaded, unpacking, 5 of 7 layers done"},
		{observability.PullProgress{Bytes: mib, Total: 2 * mib, TotalKnown: true, Layers: 1, At: 1000}, 121_000, "1 of 2 MiB, 0 of 1 layers, no data for 2m0s"},
	} {
		if got := pullLine(c.p, c.at); got != c.want {
			t.Errorf("%+v at %d: %q, want %q", c.p, c.at, got, c.want)
		}
	}
}
