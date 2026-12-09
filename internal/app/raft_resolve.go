// SPDX-License-Identifier: Apache-2.0

package app

import (
	"sync/atomic"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// raftMembers keeps the member directory the Raft transport resolves peers
// from. The transport resolves a peer on every AppendEntries, heartbeats
// included, so decoding the member book there each time was the largest
// idle cost of a leader (2026-11-30 lab profile: Policy.Members under
// raftTransport.call, about a tenth of sfcd's CPU). The directory is decoded
// again only when an object of the member book moved: the mark of the
// "control/members" prefix covers the book key and its records.
type raftMembers struct {
	last atomic.Pointer[raftMembersView]
	// book is the prefix whose mark keys the memo; empty is the member
	// book. Tests set their own (control/ keys need the module reducer).
	book string
}

type raftMembersView struct {
	mark state.ObjectsMark
	d    membership.Directory
}

// directory returns decode(s), from the last decode when the member book
// did not move. Callers only read it.
func (m *raftMembers) directory(s state.State, decode func(state.State) (membership.Directory, error)) (membership.Directory, error) {
	book := m.book
	if book == "" {
		book = control.MembersKey
	}
	mark := s.ObjectsMark(book)
	if v := m.last.Load(); v != nil && v.mark == mark && mark != (state.ObjectsMark{}) {
		return v.d, nil
	}
	d, err := decode(s)
	if err != nil {
		return d, err
	}
	m.last.Store(&raftMembersView{mark: mark, d: d})
	return d, nil
}
