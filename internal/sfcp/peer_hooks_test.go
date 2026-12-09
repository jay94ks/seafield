// SPDX-License-Identifier: Apache-2.0

package sfcp

import "testing"

// Raft contact, the observation cache and the alarm cache each register a
// peer hook; a later one must not replace an earlier one.
func TestPeerHooksAddUp(t *testing.T) {
	tr := &Transport{}
	var got []string
	tr.OnPeerConnected(func(Peer) { got = append(got, "raft") })
	tr.OnPeerConnected(func(Peer) { got = append(got, "observations") })
	tr.OnPeerLost(func(Peer) {})
	tr.OnPeerLost(func(Peer) {})
	for _, f := range tr.peerFound {
		f(Peer{})
	}
	if len(got) != 2 || got[0] != "raft" || len(tr.peerLost) != 2 {
		t.Fatal(got, len(tr.peerLost))
	}
}
