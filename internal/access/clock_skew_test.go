// SPDX-License-Identifier: Apache-2.0

package access

import "testing"

// A time another machine stamped may be up to ClockSkewDefaultSeconds ahead of
// or behind this clock; on the unsigned paths now-at must not wrap.
func TestRecentAcceptsSmallFutureSkewWithoutUnsignedWrap(t *testing.T) {
	const now = 1_000_000
	for _, c := range []struct {
		at   uint64
		want bool
	}{{now + 5, true}, {now + ClockSkewDefaultSeconds, true}, {now + ClockSkewDefaultSeconds + 1, false}, {now, true}, {now - 30, true}, {now - 30 - ClockSkewDefaultSeconds, true}, {now - 31 - ClockSkewDefaultSeconds, false}} {
		if got := Recent(c.at, uint64(now), 30); got != c.want {
			t.Fatalf("uint64 at=now%+d: %v", int64(c.at)-now, got)
		}
		if got := Recent(int64(c.at), int64(now), 30); got != c.want {
			t.Fatalf("int64 at=now%+d: %v", int64(c.at)-now, got)
		}
	}
	if !RecentMillis(uint64(now+5000), uint64(now), 30000) || RecentMillis(uint64(now+ClockSkewDefaultSeconds*1000+1), uint64(now), 30000) || RecentMillis(uint64(now-30001-ClockSkewDefaultSeconds*1000), uint64(now), 30000) || !RecentMillis(uint64(now-30000-ClockSkewDefaultSeconds*1000), uint64(now), 30000) {
		t.Fatal("milliseconds")
	}
}
