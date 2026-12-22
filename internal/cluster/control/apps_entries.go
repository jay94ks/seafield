// SPDX-License-Identifier: Apache-2.0

package control

import (
	"iter"
	"maps"
)

// The app book's rows are reached only through these accessors, so the
// storage behind them (one in-memory map today) can change without touching
// the call sites. Each accessor keeps the map semantics the call sites had.

// entry returns the app's row, or the zero row when the app is unknown.
func (a Apps) entry(key string) appEntry {
	e, ok := a.appEntries[key]
	if !ok {
		return e
	}
	return a.own(key, e)
}

// lookup returns the app's row and whether the app is known.
func (a Apps) lookup(key string) (appEntry, bool) {
	entry, ok := a.appEntries[key]
	if !ok {
		return entry, false
	}
	return a.own(key, entry), true
}

// setEntry stores the app's row.
func (a Apps) setEntry(key string, entry appEntry) {
	if a.pending != nil && a.pending.built() {
		s, r := pendingKeys(a.appEntries[key])
		a.pending.drop(key, s, r)
		s, r = pendingKeys(entry)
		a.pending.add(key, s, r)
	}
	a.appEntries[key] = entry
	if a.lazy != nil {
		a.lazy.touched[key] = struct{}{}
	}
}

// count is the number of apps in the book.
func (a Apps) count() int { return len(a.appEntries) }

// each iterates every app in the book (unordered, like the map it replaces).
func (a Apps) each() iter.Seq2[string, appEntry] { return maps.All(a.appEntries) }

// keys iterates every app key (unordered).
func (a Apps) keys() iter.Seq[string] { return maps.Keys(a.appEntries) }

// entryMap is the whole row map, for the few callers that encode or clone it.
func (a Apps) entryMap() map[string]appEntry { return a.appEntries }

// setEntries replaces the whole row map.
func (a *Apps) setEntries(entries map[string]appEntry) {
	a.appEntries = entries
	a.pending = &appPending{}
	if a.lazy != nil {
		// The rows of the new map may be borrowed or built by the caller from
		// borrowed ones: each is copied when first handed out.
		a.lazy = newLazyRows(^uint64(0)) // no row is provably the committed one
	}
}
