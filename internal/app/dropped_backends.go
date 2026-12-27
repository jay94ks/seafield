// SPDX-License-Identifier: Apache-2.0

package app

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/storage"
)

type rowKey struct {
	gateway                [32]byte
	ingress, service, task string
	generation             uint64
}

// droppedRows is this node's memory of the rows it listed last and of the
// ones a change dropped. Both are also kept in the node's store: a listener
// may still serve by a dropped row after sfcd restarts, also by one that a
// change dropped while sfcd was not running.
type droppedRows struct {
	index uint64
	last  map[rowKey]ownedBackend
	held  map[rowKey]ownedBackend
	// loaded: the stored rows were read. changed: last or held differs from
	// them. failed is the store failure last logged.
	loaded, changed bool
	failed          string
}

// storedRows is the record of droppedRows in the node's store.
type storedRows struct {
	Last, Held []ownedBackend
}

// fail logs a store failure once, until it changes or the store works again.
func (d *droppedRows) fail(err error) {
	why := ""
	if err != nil {
		why = err.Error()
	}
	if why != "" && why != d.failed {
		log.Printf("ingress: the dropped backend rows are not kept across restarts: %v", err)
	}
	d.failed = why
}

// droppedRowsKey is where the node's store keeps the held rows.
const droppedRowsKey = "ingress/dropped-rows"

func keyOf(o ownedBackend) rowKey {
	return rowKey{o.Gateway, o.Key, o.Service, o.Backend.Task, o.Backend.Generation}
}

// load takes the stored rows. The held ones count until stands refuses them;
// the listed ones are what the next observe compares with.
func (d *droppedRows) load(raw []byte) error {
	d.loaded = true
	if len(raw) == 0 {
		return nil
	}
	var stored storedRows
	if err := json.Unmarshal(raw, &stored); err != nil {
		return err
	}
	byKey := func(rows []ownedBackend) map[rowKey]ownedBackend {
		out := make(map[rowKey]ownedBackend, len(rows))
		for _, o := range rows {
			out[keyOf(o)] = o
		}
		return out
	}
	d.last, d.held = byKey(stored.Last), byKey(stored.Held)
	return nil
}

// stored is what to write when the rows changed, nil when they did not.
func (d *droppedRows) stored() ([]byte, error) {
	if !d.changed {
		return nil, nil
	}
	sorted := func(rows map[rowKey]ownedBackend) []ownedBackend {
		return slices.SortedFunc(maps.Values(rows), func(a, b ownedBackend) int {
			return strings.Compare(fmt.Sprint(keyOf(a)), fmt.Sprint(keyOf(b)))
		})
	}
	return json.Marshal(storedRows{sorted(d.last), sorted(d.held)})
}

// observe takes the rows listed at state index, moving the ones that are no
// longer listed into held. A row stays held until stands refuses it: a listener keeps serving by it
// while nothing newer is healthy.
func (d *droppedRows) observe(index uint64, rows []ownedBackend) {
	if index < d.index {
		return
	}
	d.index = index
	cur := make(map[rowKey]ownedBackend, len(rows))
	for _, o := range rows {
		k := keyOf(o)
		cur[k] = o
		if _, held := d.held[k]; held {
			delete(d.held, k)
			d.changed = true
		}
	}
	for k, o := range d.last {
		if _, listed := cur[k]; listed || o.Backend.Draining || o.Backend.Suspended {
			continue
		}
		if d.held == nil {
			d.held = map[rowKey]ownedBackend{}
		}
		d.held[k] = o
		d.changed = true
	}
	if !maps.EqualFunc(d.last, cur, func(a, b ownedBackend) bool { return reflect.DeepEqual(a, b) }) {
		d.changed = true
	}
	d.last = cur
}

// standing returns the held rows that stands allows. A row it refuses is
// forgotten.
func (d *droppedRows) standing(stands func(ownedBackend) bool) []ownedBackend {
	var out []ownedBackend
	for k, h := range d.held {
		if !stands(h) {
			delete(d.held, k)
			d.changed = true
			continue
		}
		out = append(out, h)
	}
	return out
}

// heldBackends are the rows of this node that a listener just dropped and a
// gateway may still send to.
func (r *Runtime) heldBackends(s state.State, p control.ResourceProjection, self [32]byte) []ownedBackend {
	r.liveBackends.mu.Lock()
	defer r.liveBackends.mu.Unlock()
	d := &r.liveBackends.dropped
	var failed error
	if !d.loaded && r.reports != nil {
		raw, err := r.reports.Get(droppedRowsKey)
		if errors.Is(err, storage.ErrMissing) {
			err = nil
		}
		if err == nil {
			err = d.load(raw)
		}
		failed = err
	}
	d.observe(s.Index(), ownedBackends(p, self))
	out := d.standing(func(o ownedBackend) bool {
		return r.controlPolicy.DroppedRowStands(s, p, o.Key, o.Gateway, o.Backend.Task, o.Backend.Generation)
	})
	if r.reports != nil {
		raw, err := d.stored()
		if err == nil && raw != nil {
			err = r.reports.Write(map[string][]byte{droppedRowsKey: raw})
		}
		if err == nil {
			d.changed = false
		}
		d.fail(cmp.Or(failed, err))
	}
	return out
}
