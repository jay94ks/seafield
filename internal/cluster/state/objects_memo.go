// SPDX-License-Identifier: Apache-2.0

package state

import (
	"sync"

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
func allObjects(t tree[Object]) map[string]Object {
	objectsMemo.Lock()
	defer objectsMemo.Unlock()
	for _, e := range objectsMemo.entries {
		if e.root == t.root {
			return e.objects
		}
	}
	v := make(map[string]Object, t.root.Len())
	t.walk("", func(key string, o Object) bool {
		v[key] = o
		return true
	})
	// A few recent trees: the committed one and the candidates checked on
	// top of it. The oldest entry is replaced first.
	objectsMemo.entries[objectsMemo.next] = objectsMemoEntry{t.root, v}
	objectsMemo.next = (objectsMemo.next + 1) % len(objectsMemo.entries)
	return v
}

type objectsMemoEntry struct {
	root    *iradix.Tree
	objects map[string]Object
}

var objectsMemo struct {
	sync.Mutex
	entries [4]objectsMemoEntry
	next    int
}
