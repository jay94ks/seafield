// SPDX-License-Identifier: Apache-2.0

package sfcp

import (
	"sync"
	"sync/atomic"
	"time"
)

// The relay's flow table: one entry per (from, to) pair this node forwarded
// for lately. An entry takes one connection and TransitFlowBytes of the
// node's shared budget (internal/rolebudget, the relay role) while it lasts
// and goes after transitFlowIdle without a datagram; a pair that does not fit
// is dropped with a named reason, never forwarded for free.

const (
	// TransitFlowBytes is what one flow entry is charged: its key, its
	// timestamp and the map's own overhead.
	TransitFlowBytes = 4 << 10
	// MaxTransitFlows is the most flows one relay keeps (relay-0.2.md 2).
	MaxTransitFlows = 64 << 10
	// transitFlowIdle is how long a silent flow is kept.
	transitFlowIdle = 60 * time.Second

	// TransitBudgetUsed: the relay's share of the node budget is used up.
	TransitBudgetUsed TransitReason = "the relay's share of the node budget is used up"
	// TransitFlowsFull: the flow table is at its limit.
	TransitFlowsFull TransitReason = "the relay's flow table is full"
)

// FlowCharger is the node budget the relay's flows take from
// (internal/rolebudget with the relay role): refused when the share is used
// up, given back when the flow ends.
type FlowCharger interface {
	Use(bytes int64) error
	Release(bytes int64)
}

type flowKey struct{ from, to Identity }

type flowEntry struct {
	last    time.Time
	charger FlowCharger // what this flow was charged to, nil for none
}

type flowTable struct {
	mu      sync.Mutex
	m       map[flowKey]*flowEntry
	timer   *time.Timer
	charger atomic.Pointer[FlowCharger]
	idle    time.Duration // transitFlowIdle, shortened by tests
}

// SetFlowCharger sets (nil clears) the budget the relay's flows are charged
// to. A flow already kept stays charged to the budget it was admitted under.
func (t *Transport) SetFlowCharger(c FlowCharger) {
	if c == nil {
		t.transit.flows.charger.Store(nil)
		return
	}
	t.transit.flows.charger.Store(&c)
}

// FlowCount is how many flows this relay keeps now.
func (t *Transport) FlowCount() int {
	f := &t.transit.flows
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.m)
}

// admitFlow notes a datagram of the pair and says why it cannot be kept ("" when
// it can).
func (t *Transport) admitFlow(from, to Identity, limit int) TransitReason {
	f := &t.transit.flows
	now := time.Now()
	f.mu.Lock()
	defer f.mu.Unlock()
	k := flowKey{from, to}
	if e, ok := f.m[k]; ok {
		e.last = now
		return TransitUsable
	}
	if len(f.m) >= limit {
		return TransitFlowsFull
	}
	var charger FlowCharger
	if p := f.charger.Load(); p != nil {
		charger = *p
		if charger.Use(TransitFlowBytes) != nil {
			return TransitBudgetUsed
		}
	}
	if f.m == nil {
		f.m = map[flowKey]*flowEntry{}
	}
	f.m[k] = &flowEntry{last: now, charger: charger}
	f.scheduleLocked()
	return TransitUsable
}

func (f *flowTable) idleTime() time.Duration {
	if f.idle > 0 {
		return f.idle
	}
	return transitFlowIdle
}

// scheduleLocked arms the sweep while the table has entries; an empty table
// has no timer, so an idle relay does nothing.
func (f *flowTable) scheduleLocked() {
	if f.timer == nil {
		f.timer = time.AfterFunc(f.idleTime()/2, f.sweep)
	}
}

func (f *flowTable) sweep() {
	f.mu.Lock()
	defer f.mu.Unlock()
	cut := time.Now().Add(-f.idleTime())
	for k, e := range f.m {
		if e.last.Before(cut) {
			if e.charger != nil {
				e.charger.Release(TransitFlowBytes)
			}
			delete(f.m, k)
		}
	}
	f.timer = nil
	if len(f.m) > 0 {
		f.scheduleLocked()
	}
}

// trimFlows drops the flows beyond limit, the longest silent first, so a
// permit whose flow limit was lowered applies to the flows already kept and
// not only to new ones.
func (t *Transport) trimFlows(limit int) {
	f := &t.transit.flows
	f.mu.Lock()
	defer f.mu.Unlock()
	for len(f.m) > limit {
		var oldest flowKey
		var at time.Time
		first := true
		for k, e := range f.m {
			if first || e.last.Before(at) {
				oldest, at, first = k, e.last, false
			}
		}
		if e := f.m[oldest]; e.charger != nil {
			e.charger.Release(TransitFlowBytes)
		}
		delete(f.m, oldest)
	}
}
