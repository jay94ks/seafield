// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"testing"
)

// An owned view borrows its rows and copies one when it is first handed out.
func TestOwnedAppsCopyRowsLazily(t *testing.T) {
	f, _, _ := observedTaskFixture(t, "local")
	for i, ip := range []string{"10.80.1.3", "10.80.1.4"} {
		managedDNSTaskCoreBegin(t, f, "extra-"+string(rune('0'+i)), ip, "x"+string(rune('0'+i)))
	}
	borrowed, err := f.p.readOnlyApps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	a, err := f.p.Apps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	if a.count() != 3 || a.count() != borrowed.count() {
		t.Fatal("the owned view lost rows", a.count())
	}
	for key := range a.keys() {
		if !a.untouched(key) {
			t.Fatal("a row was copied before anyone asked for it", key)
		}
	}
	// A scan does not copy.
	n := 0
	for range a.each() {
		n++
	}
	for key := range a.keys() {
		if !a.untouched(key) {
			t.Fatal("a scan copied a row", key)
		}
	}
	// The first entry copies that row only, and a write to it never reaches
	// the borrowed book.
	key := appKey("tenant", "extra-0")
	e := a.entry(key)
	if a.untouched(key) {
		t.Fatal("a row handed out is still borrowed")
	}
	others := 0
	for k := range a.keys() {
		if k != key && a.untouched(k) {
			others++
		}
	}
	if n != 3 || others != 2 {
		t.Fatal("entry copied more than the row asked for", n, others)
	}
	before := appEntryMetadata(borrowed.entry(key))
	e.LastVersion += 7
	e.Origin.RequestID += "x"
	a.setEntry(key, e)
	if !bytes.Equal(before, appEntryMetadata(borrowed.entry(key))) {
		t.Fatal("a write to the owned row reached the borrowed book")
	}
	if got := a.entry(key); got.LastVersion != e.LastVersion {
		t.Fatal("the owned row lost its write")
	}
	// An unknown app is not a row.
	if _, ok := a.lookup("tenant/none"); ok || a.entry("tenant/none").LastVersion != 0 {
		t.Fatal("unknown app")
	}
}

// An owned view whose rows were not touched writes no row and the same root
// but the next revision; with reuse off the full encode stores the same bytes.
func TestUntouchedRowsAreTheCommittedRows(t *testing.T) {
	f, _, _ := observedTaskFixture(t, "local")
	managedDNSTaskCoreBegin(t, f, "extra-0", "10.80.1.3", "x0")
	managedDNSTaskCoreBegin(t, f, "extra-1", "10.80.1.4", "x1")
	a, err := f.p.Apps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	fast, why := f.p.appsCheckpointBody(f.s, a, 0)
	if why != "" {
		t.Fatal(why)
	}
	appRowReuse = false
	full, err := f.p.Apps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	slow, why := f.p.appsCheckpointBody(f.s, full, 0)
	appRowReuse = true
	if why != "" || !bytes.Equal(fast.bytes(), slow.bytes()) {
		t.Fatal("the untouched fast path stores other bytes than a full encode", why)
	}
	if len(fast.Changed) != 0 || len(slow.Changed) != 0 || len(fast.Removed) != 0 {
		t.Fatal("an unchanged book writes rows", fast.Changed, slow.Changed, fast.Removed)
	}
	// Nothing was handed out by writing the book.
	for key := range a.keys() {
		if !a.untouched(key) {
			t.Fatal("writing the book copied a row", key)
		}
	}
	// A row that was handed out is compared again, and written when it changed.
	key := appKey("tenant", "extra-0")
	e := a.entry(key)
	e.Origin.RequestID += "x"
	a.setEntry(key, e)
	changed, why := f.p.appsCheckpointBody(f.s, a, 0)
	if why != "" || len(changed.Changed) != 1 || changed.Changed[0] != key {
		t.Fatal("a changed row was not written", why, changed.Changed)
	}
}
