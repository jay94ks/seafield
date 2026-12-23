// SPDX-License-Identifier: Apache-2.0

package transitpath

import (
	"sync"
	"time"
)

// Defaults of the per-flow table.
const (
	DefaultMaxFlows = 1024
	DefaultFlowIdle = 30 * time.Second
)

// Flows keeps one Chooser per flow (the hash of its 5-tuple) of one network
// and peer, so a busy flow, which never has a quiet gap, stays on its relay
// while another flow of the same pair moves. The table is bounded and a flow
// idle for Idle is forgotten; when it is full, new flows share one Chooser of
// the pair (OnFull tells once when that starts and once when it ends).
type Flows struct {
	Max  int
	Idle time.Duration
	// OnFull is called with true when the table became full and false when
	// it has room again. It is called without the table's lock held.
	OnFull func(full bool)

	mu     sync.Mutex
	m      map[uint64]*flowChooser
	shared Chooser
	full   bool
	// sweptAt is when idle flows were last looked for.
	sweptAt time.Time
}

type flowChooser struct {
	c    Chooser
	last time.Time
}

// sweepEvery is how often idle flows are looked for: a sweep walks the table,
// so it is never done per packet.
const sweepEvery = time.Second

// Choose decides the path of one packet of flow.
func (f *Flows) Choose(flow uint64, now time.Time, in Input) Pick {
	f.mu.Lock()
	max, idle := f.Max, f.Idle
	if max <= 0 {
		max = DefaultMaxFlows
	}
	if idle <= 0 {
		idle = DefaultFlowIdle
	}
	if f.m == nil {
		f.m = map[uint64]*flowChooser{}
	}
	var notify *bool
	// Idle flows are dropped at most once a second, full table or not. The
	// table leaves "full" only below three quarters of Max, so a flow that
	// ends and another that starts do not flip the state (and the log) back
	// and forth.
	if now.Sub(f.sweptAt) >= sweepEvery {
		f.sweptAt = now
		for k, v := range f.m {
			if now.Sub(v.last) >= idle {
				delete(f.m, k)
			}
		}
		if f.full && len(f.m) < max*3/4 {
			f.full = false
			v := false
			notify = &v
		}
	}
	e := f.m[flow]
	if e == nil {
		if f.full || len(f.m) >= max {
			if !f.full {
				f.full = true
				v := true
				notify = &v
			}
			pick := f.shared.Choose(now, in)
			f.mu.Unlock()
			f.tell(notify)
			return pick
		}
		e = &flowChooser{}
		f.m[flow] = e
	}
	e.last = now
	pick := e.c.Choose(now, in)
	f.mu.Unlock()
	f.tell(notify)
	return pick
}

func (f *Flows) tell(full *bool) {
	if full != nil && f.OnFull != nil {
		f.OnFull(*full)
	}
}

// Len is how many flows the table keeps.
func (f *Flows) Len() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.m)
}
