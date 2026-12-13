// SPDX-License-Identifier: Apache-2.0

package control

import (
	"sync"
	"sync/atomic"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// goalMemo keeps the decoded GoalResources of each live goal object, so a
// projection of the next committed state decodes only the goals that changed
// (devel/design/incremental-validation.md 3.4). Validation builds a projection
// of the whole state for every Raft entry; one entry changes a few objects, but
// every goal under network/, workload/ and ingress/ was decoded again.
//
// DecodeGoalResources is a pure function of (cluster, key, object), so an entry
// is reused only for the same cluster and the same Revision, Generation and
// Value; any other object is decoded again. Failures are never kept.
//
// The memo holds at most one entry per live goal key: after a projection
// succeeds, every entry whose key is not a goal of that projection is dropped,
// and a changed object replaces its entry. An entry's Value is the same string
// the state's object holds, so the memo adds the decoded form only, and only
// for goals that exist. It is not bounded by time.
//
// A GoalResources from the memo is shared by every projection of the same
// goal object: callers must treat what it reaches (Network, Bridge, Tunnel,
// Ingress, Reservation) as read only, as they already must for a borrowed
// projection.
var goalMemo struct {
	sync.Mutex
	cluster [32]byte
	entries map[string]goalMemoEntry
}

type goalMemoEntry struct {
	revision, generation uint64
	value                string
	goal                 deployment.GoalResources
}

// goalMemoOff turns the memo off (tests that compare with and without it).
var goalMemoOff atomic.Bool

func decodeGoalMemo(cluster [32]byte, key string, o state.Object) (deployment.GoalResources, error) {
	if goalMemoOff.Load() {
		return deployment.DecodeGoalResources(cluster, key, o)
	}
	goalMemo.Lock()
	if goalMemo.cluster == cluster {
		if e, ok := goalMemo.entries[key]; ok && e.revision == o.Revision && e.generation == o.Generation && e.value == o.Value {
			goalMemo.Unlock()
			return e.goal, nil
		}
	}
	goalMemo.Unlock()
	g, err := deployment.DecodeGoalResources(cluster, key, o)
	if err != nil {
		return g, err
	}
	goalMemo.Lock()
	if goalMemo.cluster != cluster || goalMemo.entries == nil {
		goalMemo.cluster, goalMemo.entries = cluster, map[string]goalMemoEntry{}
	}
	goalMemo.entries[key] = goalMemoEntry{o.Revision, o.Generation, o.Value, g}
	goalMemo.Unlock()
	return g, nil
}

// pruneGoalMemo drops the entries of goals the projection that just succeeded
// does not have.
func pruneGoalMemo(cluster [32]byte, live map[string]deployment.GoalResources) {
	if goalMemoOff.Load() {
		return
	}
	goalMemo.Lock()
	defer goalMemo.Unlock()
	if goalMemo.cluster != cluster {
		return
	}
	for key := range goalMemo.entries {
		if _, ok := live[key]; !ok {
			delete(goalMemo.entries, key)
		}
	}
}

// goalMemoSize is the number of entries (tests).
func goalMemoSize() int {
	goalMemo.Lock()
	defer goalMemo.Unlock()
	return len(goalMemo.entries)
}
