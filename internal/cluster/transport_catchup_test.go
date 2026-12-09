// SPDX-License-Identifier: Apache-2.0

package cluster

import (
	"testing"

	raft "github.com/hashicorp/raft"
)

// A learner catching up gets its appends without the whole-call limit;
// voters, heartbeats and votes keep it (vps1 2026-12-10: every catch-up
// batch was cancelled at 5s and sent again from the same index).
func TestCatchUpOnlyForLearnerAppends(t *testing.T) {
	tr := &raftTransport{}
	entries := &raft.AppendEntriesRequest{Entries: []*raft.Log{{Index: 1}}}
	if tr.catchUp("vps-1", 1, entries) {
		t.Fatal("no configuration lookup yet")
	}
	tr.setNonvoter(func(id raft.ServerID) bool { return id == "vps-1" })
	if !tr.catchUp("vps-1", 1, entries) {
		t.Fatal("learner append keeps the limit")
	}
	if tr.catchUp("jay-2", 1, entries) {
		t.Fatal("voter append lost the limit")
	}
	if tr.catchUp("vps-1", 1, &raft.AppendEntriesRequest{}) {
		t.Fatal("heartbeat lost the limit")
	}
	if tr.catchUp("vps-1", 2, &raft.RequestVoteRequest{}) {
		t.Fatal("vote lost the limit")
	}
	if !tr.learner("vps-1") || tr.learner("jay-2") {
		t.Fatal("snapshot limit follows the same lookup")
	}
}
