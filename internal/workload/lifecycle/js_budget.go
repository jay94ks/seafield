// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"errors"
	"sync"
)

// ErrJavaScriptBusy is a run that could not start before its deadline
// because the node's JavaScript budget, or its tenant's MaxConcurrent, was
// in use. The check is Unknown ("check-busy"); nothing ran.
var ErrJavaScriptBusy = errors.New("javascript budget busy")

// The node-wide JavaScript budget. Every QuickJS runtime in sfcd (checks
// and the syntax check at put) runs inside sfcd, so one tenant's policy
// (up to 128 runs of 1 GiB for 10 minutes) must not be able to take the
// whole node: runs hold a slot and their memory limit plus a fixed
// overhead until they end. A run waits for room until its deadline.
const (
	// nodeJavaScriptRuns is how many runtimes may exist at once.
	nodeJavaScriptRuns = 16
	// jsRuntimeOverhead is what one runtime costs beyond its heap limit
	// (the WASM module, stack and Go side buffers), counted up front.
	jsRuntimeOverhead = 16 << 20
)

// jsBudget is the gate. Waiters are served in order; one that does not fit
// the node budget holds those behind it (a large run is never starved by
// small ones), while one held only by its own tenant's MaxConcurrent lets
// later waiters of other tenants pass.
type jsBudget struct {
	mu      sync.Mutex
	runs    int
	bytes   int64
	limit   int64 // node memory budget
	slots   int
	tenants map[string]int
	queue   []*jsWaiter
}

type jsWaiter struct {
	tenant  string
	max     int // tenant MaxConcurrent; 0 = no tenant limit
	bytes   int64
	granted chan struct{}
	done    bool
}

var nodeJavaScript = newJSBudget(nodeJavaScriptRuns, nodeJavaScriptMemory())

func newJSBudget(slots int, limit int64) *jsBudget {
	return &jsBudget{slots: slots, limit: limit, tenants: map[string]int{}}
}

// acquire waits until a run of memory bytes for tenant fits (max is the
// tenant's MaxConcurrent, 0 for a run no tenant owns) or ctx ends. A run
// larger than the whole node budget is charged as the whole budget, so it
// still runs, alone.
func (b *jsBudget) acquire(ctx context.Context, tenant string, max int, memory int64) (func(), error) {
	cost := memory + jsRuntimeOverhead
	if cost > b.limit {
		cost = b.limit
	}
	w := &jsWaiter{tenant: tenant, max: max, bytes: cost, granted: make(chan struct{})}
	b.mu.Lock()
	b.queue = append(b.queue, w)
	b.grantLocked()
	b.mu.Unlock()
	select {
	case <-w.granted:
	case <-ctx.Done():
		b.mu.Lock()
		if !w.done {
			b.removeLocked(w)
			b.grantLocked()
			b.mu.Unlock()
			return nil, errors.Join(ErrJavaScriptBusy, ctx.Err())
		}
		b.mu.Unlock()
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			b.mu.Lock()
			b.runs--
			b.bytes -= w.bytes
			if w.tenant != "" {
				if b.tenants[w.tenant]--; b.tenants[w.tenant] <= 0 {
					delete(b.tenants, w.tenant)
				}
			}
			b.grantLocked()
			b.mu.Unlock()
		})
	}, nil
}

func (b *jsBudget) removeLocked(w *jsWaiter) {
	for i, q := range b.queue {
		if q == w {
			b.queue = append(b.queue[:i], b.queue[i+1:]...)
			return
		}
	}
}

func (b *jsBudget) grantLocked() {
	for i := 0; i < len(b.queue); {
		w := b.queue[i]
		if w.tenant != "" && w.max > 0 && b.tenants[w.tenant] >= w.max {
			i++ // held by its own tenant only: others may pass
			continue
		}
		if b.runs >= b.slots || b.bytes+w.bytes > b.limit {
			return // the node is full: keep the order
		}
		b.runs++
		b.bytes += w.bytes
		if w.tenant != "" {
			b.tenants[w.tenant]++
		}
		w.done = true
		close(w.granted)
		b.queue = append(b.queue[:i], b.queue[i+1:]...)
	}
}

// nodeJavaScriptMemory is the node's JavaScript memory budget: a quarter of
// the machine's memory, between 256 MiB and 4 GiB (1 GiB when unknown).
func nodeJavaScriptMemory() int64 {
	total := physicalMemory()
	if total <= 0 {
		return 1 << 30
	}
	return min(max(total/4, 256<<20), 4<<30)
}
