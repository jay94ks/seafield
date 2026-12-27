// SPDX-License-Identifier: Apache-2.0

package app

import (
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// droppedRowTime bounds how long a row a listener dropped stays connectable.
const droppedRowTime = 30 * time.Second

type rowKey struct {
	gateway                [32]byte
	ingress, service, task string
	generation             uint64
}

type droppedRow struct {
	row   ownedBackend
	since time.Time
}

// droppedRows is this node's memory of the rows it listed last and of the
// ones the newest change dropped. It is live data of the running process.
type droppedRows struct {
	index uint64
	last  map[rowKey]ownedBackend
	held  map[rowKey]droppedRow
}

// observe takes the rows listed at state index, moving the ones that are no
// longer listed into held. A newer drop of a listener replaces its older one.
func (d *droppedRows) observe(index uint64, rows []ownedBackend, now time.Time) {
	if index < d.index {
		return
	}
	d.index = index
	cur := make(map[rowKey]ownedBackend, len(rows))
	for _, o := range rows {
		k := rowKey{o.Gateway, o.Key, o.Service, o.Backend.Task, o.Backend.Generation}
		cur[k] = o
		delete(d.held, k)
	}
	changed := map[string]bool{}
	for k := range d.last {
		if _, listed := cur[k]; !listed {
			changed[k.ingress] = true
		}
	}
	for k := range d.held {
		if changed[k.ingress] {
			delete(d.held, k)
		}
	}
	for k, o := range d.last {
		if _, listed := cur[k]; listed || o.Backend.Draining || o.Backend.Suspended {
			continue
		}
		if d.held == nil {
			d.held = map[rowKey]droppedRow{}
		}
		d.held[k] = droppedRow{o, now}
	}
	d.last = cur
}

// standing returns the held rows that are in time and that stands allows. A
// row that fails either is forgotten.
func (d *droppedRows) standing(now time.Time, stands func(ownedBackend) bool) []ownedBackend {
	var out []ownedBackend
	for k, h := range d.held {
		if now.Sub(h.since) >= droppedRowTime || !stands(h.row) {
			delete(d.held, k)
			continue
		}
		out = append(out, h.row)
	}
	return out
}

// heldBackends are the rows of this node that a listener just dropped and a
// gateway may still send to.
func (r *Runtime) heldBackends(s state.State, p control.ResourceProjection, self [32]byte) []ownedBackend {
	now := time.Now()
	r.liveBackends.mu.Lock()
	defer r.liveBackends.mu.Unlock()
	r.liveBackends.dropped.observe(s.Index(), ownedBackends(p, self), now)
	return r.liveBackends.dropped.standing(now, func(o ownedBackend) bool {
		return r.controlPolicy.DroppedRowStands(s, p, o.Key, o.Gateway, o.Backend.Task, o.Backend.Generation)
	})
}
