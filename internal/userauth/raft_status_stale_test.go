// SPDX-License-Identifier: Apache-2.0

package userauth

import "testing"

// A follower whose last report is older than the freshness limit (it
// reports every 5 minutes while unwatched) is fresh on the leader while
// replication contact holds and the report is from this term.
func TestLeaderRowStaleFollowsLiveContact(t *testing.T) {
	for _, c := range []struct{ contact, term, stale bool }{
		{true, true, false},
		{false, true, true},
		{true, false, true},
		{false, false, true},
	} {
		if got := leaderRowStale(c.contact, c.term); got != c.stale {
			t.Errorf("contact=%v term=%v: stale %v", c.contact, c.term, got)
		}
	}
}
