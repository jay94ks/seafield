// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"fmt"
	"testing"
)

// A summary row is small and bounded however large the app is, and answers the
// whole-book questions the way the full entry does.
func TestAppSummaryIsBoundedAndAgreesWithTheEntry(t *testing.T) {
	f, _, _ := observedTaskFixture(t, "local")
	for i := 0; i < 5; i++ {
		managedDNSTaskCoreBegin(t, f, fmt.Sprintf("extra-%d", i), fmt.Sprintf("10.80.1.%d", 3+i), fmt.Sprintf("x%d", i))
	}
	apps, err := f.p.Apps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	if apps.count() < 2 {
		t.Fatal("fixture has too few apps")
	}
	for key, e := range apps.each() {
		s := summarize(e)
		raw, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		if limit := maxSummaryBytes + 32*len(s.Nodes); len(raw) > limit {
			t.Errorf("%s: summary is %d bytes, limit %d", key, len(raw), limit)
		}
		if len(raw) >= len(mustJSON(t, e))/2 {
			t.Errorf("%s: summary (%d) is not much smaller than the entry (%d)", key, len(raw), len(mustJSON(t, e)))
		}
		if got, want := s.Claims, uint32(len(e.readClaims())); got != want {
			t.Errorf("%s: claims %d != %d", key, got, want)
		}
		if (s.Flags&summaryStandalone != 0) != (e.Standalone != nil) || (s.Flags&summaryDown != 0) != (e.Down != nil) || (s.Flags&summarySyncing != 0) != (e.PendingSync != nil) || (s.Flags&summaryDelivery != 0) != (e.Delivery != nil) {
			t.Errorf("%s: flags %b disagree with the entry", key, s.Flags)
		}
		if _, retiring := e.Inventory.Retirement(); retiring != (s.Flags&summaryRetiring != 0) {
			t.Errorf("%s: retiring flag disagrees", key)
		}
		for _, c := range e.readClaims() {
			if c.Step.Node != "" && !s.touches(c.Step.Node) {
				t.Errorf("%s: summary misses node %q", key, c.Step.Node)
			}
		}
		if s.touches("no-such-node") {
			t.Errorf("%s: summary names a node it does not touch", key)
		}
		if s.Tenant+"/"+s.App == "" || appKey(s.Tenant, s.App) != key {
			t.Errorf("%s: row names %s/%s", key, s.Tenant, s.App)
		}
	}
}
