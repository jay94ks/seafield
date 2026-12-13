// SPDX-License-Identifier: Apache-2.0

package state

import (
	"maps"
	"sync"
	"sync/atomic"

	iradix "github.com/hashicorp/go-immutable-radix"
)

// allObjects is every object of one immutable tree, built once per tree.
// State.Objects("") hands each caller its own copy of it: a map copy is a
// few memory moves, a tree walk allocates every key again. The managed pass,
// the FSM's candidate check and the ingress all asked for the whole map of
// the same committed tree, twenty call sites in all; on vps1's single vCPU
// those walks were 18% of sfcd during an app deploy (lab profile
// 2026-12-08). A tree root is never changed in place (tree.go), so its
// pointer names its contents exactly.
func allObjects(s State) map[string]Object {
	t := s.objects
	objectsMemo.Lock()
	if v := objectsMemo.find(t.root); v != nil {
		objectsMemo.Unlock()
		return v
	}
	// A candidate is the committed parent plus the keys one apply wrote
	// (s.touched). When the parent's map is still here, copy it and apply
	// those keys: no tree walk and no key string is allocated again. The result
	// is the map a walk would build, because every write goes through
	// putObject/dropObject, which record the key.
	var parent map[string]Object
	if s.objectsParent != nil && s.touched != nil && len(s.touched.objects) <= maxDeltaKeys {
		parent = objectsMemo.find(s.objectsParent)
	}
	objectsMemo.Unlock()
	var v map[string]Object
	if parent != nil {
		v = maps.Clone(parent)
		for key := range s.touched.objects {
			if o, ok := t.get(key); ok {
				v[key] = o
			} else {
				delete(v, key)
			}
		}
	} else {
		v = make(map[string]Object, t.root.Len())
		t.walk("", func(key string, o Object) bool {
			v[key] = o
			return true
		})
	}
	objectsMemo.Lock()
	defer objectsMemo.Unlock()
	if again := objectsMemo.find(t.root); again != nil {
		return again
	}
	// A few recent trees: the committed one and the candidates checked on
	// top of it. The oldest entry is replaced first. The maps together stay
	// under the byte budget: a map above it (a very large state) is handed to
	// this caller only and left to the collector.
	cost := objectsMapCost(len(v))
	if cost > objectsMemoBudget.Load() {
		return v
	}
	just := objectsMemo.next
	objectsMemo.entries[just] = objectsMemoEntry{t.root, v, cost}
	objectsMemo.next = (just + 1) % len(objectsMemo.entries)
	for objectsMemo.total() > objectsMemoBudget.Load() {
		// Drop the oldest of the others until what is kept fits.
		dropped := false
		for i := 0; i < len(objectsMemo.entries) && !dropped; i++ {
			j := (objectsMemo.next + i) % len(objectsMemo.entries)
			if j != just && objectsMemo.entries[j].objects != nil {
				objectsMemo.entries[j] = objectsMemoEntry{}
				dropped = true
			}
		}
		if !dropped {
			break
		}
	}
	return v
}

// objectsMemoBudget is the most bytes the memoized whole-state maps may hold
// together. The app sets it from the node's RAM (SetObjectsMemoBudget); before
// that it is small, so a tool or test never holds a large state twice.
var objectsMemoBudget atomic.Uint64

func init() { objectsMemoBudget.Store(32 << 20) }

// SetObjectsMemoBudget sets the byte budget of the memoized whole-state maps.
func SetObjectsMemoBudget(bytes uint64) { objectsMemoBudget.Store(bytes) }

// objectsMapCost estimates what a map of n objects holds: lab 2026-12-12
// measured about 125 bytes a row for the map and its keys; round up.
func objectsMapCost(n int) uint64 { return uint64(n) * 160 }

func (m *objectsMemoState) total() uint64 {
	var sum uint64
	for _, e := range m.entries {
		sum += e.cost
	}
	return sum
}

// maxDeltaKeys is the most keys an apply may have written for the parent's
// map to be patched rather than the tree walked again.
const maxDeltaKeys = 4096

func (m *objectsMemoState) find(root *iradix.Tree) map[string]Object {
	for _, e := range m.entries {
		if e.root == root && root != nil {
			return e.objects
		}
	}
	return nil
}

type objectsMemoEntry struct {
	root    *iradix.Tree
	objects map[string]Object
	cost    uint64
}

type objectsMemoState struct {
	sync.Mutex
	entries [4]objectsMemoEntry
	next    int
}

var objectsMemo objectsMemoState
