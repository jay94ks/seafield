// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"
	"reflect"
)

// An owned apps view used to copy every row through JSON up front (about
// 45 µs per app), although a command touches one or two apps. Its rows are
// now borrowed from the decoded book and a row is copied the first time
// entry or lookup hands it out, so the copy costs what the command touches.
// Only each (and keys, count) hand out borrowed rows; they are for scans that
// read, which is what every caller does with them (a borrowed book is
// already read through each, and shadowBorrowedApps checks it in tests).
// A row that was never handed out through entry/lookup and never set is
// provably the committed row: appsCheckpointBody reuses its stored bytes
// without comparing it.
type lazyRows struct {
	touched map[string]struct{}
	// base is the revision of the committed book the rows were borrowed from.
	base uint64
	// failed is set when a row could not be copied; the book then refuses to
	// be written (appsCheckpointBody).
	failed bool
}

func newLazyRows(base uint64) *lazyRows {
	return &lazyRows{touched: map[string]struct{}{}, base: base}
}

// untouched reports whether the row of key is still the borrowed one.
func (a Apps) untouched(key string) bool {
	if a.lazy == nil {
		return false
	}
	_, touched := a.lazy.touched[key]
	return !touched
}

// own returns the row of key as the caller's own copy, copying it on first use.
func (a Apps) own(key string, e appEntry) appEntry {
	if a.lazy == nil {
		return e
	}
	if _, touched := a.lazy.touched[key]; touched {
		return e
	}
	owned, err := ownEntry(e)
	if err != nil {
		// Never hand out the borrowed row: a caller may change what it gets.
		// The empty row is what an unknown app reads as, and the book refuses
		// every write afterwards (BOOK_COPY).
		a.lazy.failed = true
		return appEntry{}
	}
	a.lazy.touched[key] = struct{}{}
	a.appEntries[key] = owned
	return owned
}

// ownEntry copies the control metadata of e through JSON. Decode into a zero
// destination: reusing e's maps/slices would let json.Unmarshal overwrite the
// borrowed interpretation in place. The private deployment records would
// serialize as {}, so the immutable values are restored.
func ownEntry(e appEntry) (appEntry, error) {
	raw, err := json.Marshal(e)
	var copied appEntry
	if err != nil || json.Unmarshal(raw, &copied) != nil {
		return appEntry{}, ErrCatalog
	}
	copied.Inventory = e.Inventory
	if e.Delivery != nil {
		delivery := *e.Delivery
		copied.Delivery = &delivery
	}
	return copied, nil
}

// ownSources copies the binding sources through JSON.
func ownSources(in []AppBindingSource) ([]AppBindingSource, error) {
	raw, err := json.Marshal(in)
	var out []AppBindingSource
	if err != nil || json.Unmarshal(raw, &out) != nil {
		return nil, ErrCatalog
	}
	return out, nil
}

// Same reports whether a and b hold the same apps. Which rows were handed out
// is bookkeeping, not state, so every row is handed out before comparing.
func (a Apps) Same(b Apps) bool {
	for key := range a.keys() {
		a.entry(key)
	}
	for key := range b.keys() {
		b.entry(key)
	}
	a.lazy, b.lazy = nil, nil
	a.rootRaw, b.rootRaw, a.marks, b.marks = nil, nil, nil, nil
	return reflect.DeepEqual(a, b)
}
