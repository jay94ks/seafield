// SPDX-License-Identifier: Apache-2.0

package ingress

// PoolState is what a caller that derives a dynamic pool needs from the
// instance already kept under its key.
type PoolState struct {
	// Generation is the kept instance's generation.
	Generation uint64
	// Owner is the Owner of the kept source. A pool kept across a node key
	// rotation keeps it: Owner is part of the native source, so a new one at
	// the same generation is refused.
	Owner string
	// Live is the generation of backend ID that the kept view still serves
	// (the pending update's target when there is one), 0 when none does.
	Live uint64
	// Top is the highest generation of backend ID anywhere in the record:
	// the source, a pending update, the balancer journals (draining ones
	// included) and the balancer's floor, the last generation it took.
	Top uint64
	// Binding is the kept binding revision: the pending update's when there
	// is one. A source changing the backends must move past it.
	Binding uint64

	membership string
}

// Changes says whether s changes the kept backends (the pending update's
// target when there is one); then s.BindingRevision must exceed Binding.
func (p PoolState) Changes(s Spec) bool { return membershipValue(s) != p.membership }

// Pool reports PoolState for backend id of the instance under key; false
// when no instance is kept there.
func (m *Manager) Pool(key, id string) (PoolState, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.instances[key]
	if m.closed || i == nil {
		return PoolState{}, false
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	r := i.record
	p := PoolState{Generation: r.Generation, Owner: r.Spec.Owner, Binding: r.Spec.BindingRevision}
	effective := r.Spec
	if r.Update != nil {
		effective = r.Update.Target
		p.Binding = max(p.Binding, effective.BindingRevision)
	}
	p.membership = membershipValue(effective)
	top := func(s Spec) {
		for _, svc := range s.Services {
			for _, b := range svc.Backends {
				if b.ID == id {
					p.Top = max(p.Top, b.Generation)
				}
			}
		}
	}
	top(r.Spec)
	top(effective)
	// The balancer takes a generation once: one at or below its floor that
	// it does not hold now can never serve (it was removed), even when a
	// pending update still names it.
	floor := uint64(0)
	held := map[uint64]bool{}
	for _, j := range r.Balances {
		floor = max(floor, j.Floors[id])
		for _, b := range j.Backends {
			if b.Spec.ID == id {
				p.Top = max(p.Top, b.Spec.Generation)
				held[b.Spec.Generation] = true
			}
		}
	}
	p.Top = max(p.Top, floor)
	if !r.Spec.Lifecycle.Drain {
		for _, svc := range effective.Services {
			for _, b := range svc.Backends {
				if b.ID == id && !b.Draining && (b.Generation > floor || held[b.Generation]) {
					p.Live = max(p.Live, b.Generation)
				}
			}
		}
	}
	return p, true
}

// NextBackendGeneration is the generation a pool's single backend id takes:
// the one it serves now, or one past every generation the record still
// holds. A backend that left the pool may still drain under its old
// generation, and a drained generation never serves again, so a backend
// that comes back takes a new one.
func (p PoolState) NextBackendGeneration() uint64 {
	if p.Live != 0 {
		return p.Live
	}
	return p.Top + 1
}

// Kept returns the spec the instance under key serves from now: the pending
// update's target when there is one, else the kept spec. false when no
// instance is kept there.
func (m *Manager) Kept(key string) (Spec, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.instances[key]
	if m.closed || i == nil {
		return Spec{}, false
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.record.Update != nil {
		return i.record.Update.Target, true
	}
	return i.record.Spec, true
}
