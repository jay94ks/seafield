// SPDX-License-Identifier: Apache-2.0

package control

import (
	"sync"

	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/config"
)

// activityKey names one exact committed tree and the Policy inputs that
// decide NodeActivity; the same key gives the same answer for any owner.
type activityKey struct {
	policy       [32]byte
	genesis      config.Peer
	tree         state.ObjectsID
	index, epoch uint64
}

// maxActivityOwners bounds the memo: one entry per member key is enough, a
// larger cluster just recomputes the overflow.
const maxActivityOwners = 32

// activityMemo keeps NodeActivity answers of the last committed state read.
// The web and sfcli list nodes (each with its activity) several times a
// second; every call used to walk the builds, volumes, apps and registries
// books again (lab 2026-12-14 jay1: 19% of the leader's CPU at idle). Errors
// are never kept; a state change drops every entry.
type activityMemo struct {
	mu   sync.Mutex
	key  activityKey
	have bool
	by   map[[32]byte]lifecycle.Activity
}

var nodeActivities activityMemo

func (m *activityMemo) get(k activityKey, owner [32]byte) (lifecycle.Activity, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.have || m.key != k {
		return lifecycle.Activity{}, false
	}
	a, ok := m.by[owner]
	return a, ok
}

func (m *activityMemo) put(k activityKey, owner [32]byte, a lifecycle.Activity) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.have || m.key != k {
		m.key, m.have, m.by = k, true, map[[32]byte]lifecycle.Activity{}
	}
	if len(m.by) < maxActivityOwners {
		m.by[owner] = a
	}
}
