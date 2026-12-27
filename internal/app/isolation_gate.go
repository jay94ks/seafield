// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/jay94ks/seafield/internal/workload"
)

// No container starts before the tenant isolation of this kernel boot holds
// every Bridge it attaches to: the kernel starts without the table, and the
// engine adds no filtering of its own. This process lives inside one boot, so
// what it has applied or confirmed once is in that boot's kernel. A tenant
// kept closed (ContainIsolation) has its Bridges in the table and counts.
//
// One gate serves the server: the owners of its earlier node keys apply their
// own tables, and a Bridge in any of them is isolated.
type isolationGate struct {
	mu sync.Mutex
	// covered is every Bridge key and generation of a table applied so far.
	covered map[isolatedBridge]bool
	waiting map[string]bool // Task keys whose start waits

	// Of each owner itself: built collects the Bridges of the spec being
	// built, by device (under isolationMu), and isolated is set once the
	// owner applied a table.
	built    map[string]isolatedBridge
	isolated atomic.Bool
}

type isolatedBridge struct {
	key        string
	generation uint64
}

// gate is the server's one isolation gate, held by the current key's Runtime.
func (r *Runtime) gate() *isolationGate {
	if r.parentRuntime != nil {
		return r.parentRuntime.gate()
	}
	return &r.isolation
}

// appliedBridges are the Bridges of built (by device) that applied holds.
func appliedBridges(applied *network.IsolationSpec, built map[string]isolatedBridge) []isolatedBridge {
	var out []isolatedBridge
	if applied != nil {
		for _, b := range applied.Bridges {
			if id, ok := built[b.Device]; ok {
				out = append(out, id)
			}
		}
	}
	return out
}

// open records the Bridges of an applied table and says how many Task starts
// were waiting.
func (g *isolationGate) open(bridges []isolatedBridge) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	added := false
	for _, b := range bridges {
		if !g.covered[b] {
			if g.covered == nil {
				g.covered = map[isolatedBridge]bool{}
			}
			g.covered[b], added = true, true
		}
	}
	if !added {
		return 0
	}
	n := len(g.waiting)
	clear(g.waiting)
	return n
}

// check holds the start of the Task key with spec until its Bridges are
// isolated. The wait is logged once.
func (g *isolationGate) check(key, spec string) error {
	s, err := workload.DecodeContainer(spec)
	if err != nil {
		return err
	}
	g.mu.Lock()
	missing := ""
	for _, a := range s.Networks() {
		if !g.covered[isolatedBridge{a.Bridge, a.BridgeGeneration}] {
			missing = a.Bridge
			break
		}
	}
	if missing == "" {
		g.mu.Unlock()
		return nil
	}
	first := !g.waiting[key]
	if g.waiting == nil {
		g.waiting = map[string]bool{}
	}
	g.waiting[key] = true
	g.mu.Unlock()
	why := fmt.Sprintf("the tenant isolation of this boot does not hold %s yet", missing)
	if first {
		logsub.Warnf(logsub.Network, "task %s does not start: %s", key, why)
	}
	return errors.Join(reconcile.ErrPending, errors.New(why))
}

// isolateEarly applies the isolation before this process has once done so. A
// failure holds the starts and is reported where the pass applies it again.
func (r *Runtime) isolateEarly(v cluster.View) {
	projection, err := r.controlPolicy.ReadProjection(v.State)
	if err == nil {
		err = r.reconcileTenantIsolation(r.ctx, v, *projection)
	}
	if err != nil {
		logsub.WarnEvery(logsub.Network, "isolation-early", time.Minute, "tenant isolation is not applied, no container starts: %v", err)
	}
}

// isolationOpened records what this owner's table now holds and lets the
// starts that waited run on the next pass.
func (r *Runtime) isolationOpened(built map[string]isolatedBridge) {
	r.isolation.isolated.Store(true)
	if n := r.gate().open(appliedBridges(r.appliedIsolation(), built)); n > 0 {
		logsub.Infof(logsub.Network, "tenant isolation applied: %d waiting container start(s) go on", n)
		root := r
		for root.parentRuntime != nil {
			root = root.parentRuntime
		}
		root.wakeAt(uint64(time.Now().Unix()))
	}
}
