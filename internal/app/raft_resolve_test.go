// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// The Raft resolver decodes the member book again only when it moved.
func TestRaftMembersDecodesOnlyWhenTheBookMoves(t *testing.T) {
	s, err := state.New("admin")
	if err != nil {
		t.Fatal(err)
	}
	index := uint64(0)
	put := func(id, key string) {
		t.Helper()
		index++
		next, res, err := state.Apply(s, index, state.Command{Actor: "admin", Epoch: 1, RequestID: id, Key: key, Value: id, Expected: s.Object(key).Revision})
		if err != nil || res.Code != state.Applied {
			t.Fatal(id, res, err)
		}
		s = next
	}
	const book = "workload/members"
	put("m1", book)
	// A sibling key splits the shared tree path once; marks may move then.
	put("apps", "workload/apps")
	decodes := 0
	decode := func(state.State) (membership.Directory, error) {
		decodes++
		return membership.Directory{}, nil
	}
	m := raftMembers{book: book}
	read := func(want int) {
		t.Helper()
		if _, err := m.directory(s, decode); err != nil || decodes != want {
			t.Fatalf("decodes %d, want %d (%v)", decodes, want, err)
		}
	}
	read(1)
	read(1)
	put("other", "workload/apps")
	read(1)
	put("another", "workload/zones")
	read(1)
	put("m2", book)
	read(2)
	put("record", book+"/node-a")
	read(3)
	read(3)
}
