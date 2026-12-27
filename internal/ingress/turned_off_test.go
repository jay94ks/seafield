// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// An address that stops serving its app ends every request within seconds; an
// entry that another takes over from ends realtime connections as a leaving
// backend does and leaves ordinary requests to their limit.
func TestTurnedOffRouteEndsRequests(t *testing.T) {
	for _, c := range []struct {
		name               string
		turned             int
		realtime, ordinary time.Duration // when ended, zero for never within a minute
	}{
		{"stopped", routeStopped, 3 * time.Second, 3 * time.Second},
		{"moved", routeMoved, realtimeLeave * 3 / 2, 0},
		{"stays", routeStays, 0, 0},
	} {
		i := &instance{manager: &Manager{}, key: leaveKey, flows: map[uint64]activeFlow{}}
		ended := map[uint64]bool{}
		for id := range uint64(20) {
			end := func() { ended[id] = true }
			i.flows[id] = activeFlow{realtime: id%2 == 0, at: pinnedTo{"api", "a", 1}, turned: func() int { return c.turned }, cancel: end, cut: end}
		}
		count := func(odd uint64) (n int) {
			for id := range ended {
				if id%2 == odd {
					n++
				}
			}
			return
		}
		start := time.Now()
		for after := time.Duration(0); after <= time.Minute; after += time.Second {
			i.endLeaving(start.Add(after))
			for odd, by := range []time.Duration{c.realtime, c.ordinary} {
				n := count(uint64(odd))
				if after == 0 && n != 0 || by != 0 && after >= by && n != 10 || by == 0 && n != 0 {
					t.Fatalf("%s: %d ended of kind %d after %v", c.name, n, odd, after)
				}
			}
		}
	}
}

func TestTurnedReadsTheTree(t *testing.T) {
	m := &Manager{}
	slot := tree.Slot{ID: "s", Kind: tree.SlotBalance, Entries: []tree.Entry{{ID: "a"}, {ID: "b"}}}
	turned := m.turned("s", "a", nil)
	set := func(a, b, off bool) int {
		s := slot
		s.Off, s.Entries = off, []tree.Entry{{ID: "a", Off: a}, {ID: "b", Off: b}}
		m.SetTree(1, tree.Tree{Slots: map[string]tree.Slot{"s": s}}, nil)
		return turned()
	}
	for _, c := range []struct {
		a, b, off bool
		want      int
	}{{false, false, false, routeStays}, {true, false, false, routeMoved}, {true, true, false, routeStopped}, {false, true, false, routeStays}, {false, false, true, routeStopped}} {
		if got := set(c.a, c.b, c.off); got != c.want {
			t.Fatalf("a off %v, b off %v, slot off %v: %d", c.a, c.b, c.off, got)
		}
	}
}
