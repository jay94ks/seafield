// SPDX-License-Identifier: Apache-2.0

package state

import (
	"fmt"
	"maps"
	"runtime"
	"sync"
	"sync/atomic"
)

// A caller of SharedObjects must not write to the map it gets. In a test that
// calls GuardSharedObjectsForTest, SharedObjects hands out a private copy and
// keeps a pristine one beside it; the returned check names every call whose map
// differs from its pristine copy when it runs (the caller wrote to it).
type sharedGuard struct {
	mu    sync.Mutex
	pairs []sharedPair
}

type sharedPair struct {
	given, pristine map[string]Object
	caller          string
}

var sharedGuardOn atomic.Pointer[sharedGuard]

// GuardSharedObjectsForTest starts the guard; the returned check stops it and
// reports the first write it saw. For tests only.
func GuardSharedObjectsForTest() (check func() error) {
	g := &sharedGuard{}
	sharedGuardOn.Store(g)
	return func() error {
		sharedGuardOn.Store(nil)
		g.mu.Lock()
		defer g.mu.Unlock()
		for _, p := range g.pairs {
			if !maps.Equal(p.given, p.pristine) {
				return fmt.Errorf("a caller wrote to the map SharedObjects gave it: %s", p.caller)
			}
		}
		return nil
	}
}

func (s State) guardedObjects(g *sharedGuard) map[string]Object {
	src := s.Objects("")
	given := maps.Clone(src)
	caller := "unknown"
	if _, file, line, ok := runtime.Caller(2); ok {
		caller = fmt.Sprintf("%s:%d", file, line)
	}
	g.mu.Lock()
	g.pairs = append(g.pairs, sharedPair{given, maps.Clone(src), caller})
	g.mu.Unlock()
	return given
}
