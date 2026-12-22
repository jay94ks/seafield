// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

func rowFixture(t *testing.T, extra int) *backupCoreFixture {
	t.Helper()
	f, _, _ := observedTaskFixture(t, "local")
	for i := 0; i < extra; i++ {
		managedDNSTaskCoreBegin(t, f, fmt.Sprintf("extra-%d", i), fmt.Sprintf("10.80.1.%d", 3+i), fmt.Sprintf("x%d", i))
	}
	return f
}

// objectsUnder is key -> value of the present objects under prefix.
func objectsUnder(s state.State, prefix string) map[string]string {
	out := map[string]string{}
	for k, o := range s.RangeObjects(prefix) {
		if o.Present {
			out[k] = o.Value
		}
	}
	return out
}

// The book is a root and one checkpoint per app.
func TestAppsBookIsStoredAsRootAndRows(t *testing.T) {
	f := rowFixture(t, 2)
	rd, revision, err := f.p.readAppsRoot(f.s)
	if err != nil || len(rd.root.Keys) != 3 || !slices.IsSorted(rd.root.Keys) || rd.root.Revision != revision {
		t.Fatal("root", rd.root.Keys, err)
	}
	for _, key := range rd.root.Keys {
		if !f.s.Object(appRowKey(key)).Present {
			t.Fatal("no row object", key)
		}
		if _, err := f.p.readAppRow(f.s, key, revision); err != nil {
			t.Fatal(key, err)
		}
	}
	// The root is a checkpoint of its own: rows are not its blob parts.
	if _, _, err := readCheckpoint(f.s, AppsKey, f.p.Cluster, f.p.TrustRoot); err != nil {
		t.Fatal("the rows broke the root checkpoint", err)
	}
	// A row nobody lists is refused, and so is a row without a root.
	stray := permitDecodeWrites(t, f.s, AppsKey, map[string][]byte{AppsKey: []byte(f.s.Object(AppsKey).Value), appRowKey("tenant/ghost"): []byte("x")})
	if _, err := f.p.decodeApps(stray, rd, revision, nil); err == nil {
		t.Fatal("a row the root does not list was accepted")
	}
}

// A commit on one app writes the root and that app's row objects only: every
// other row's objects keep their bytes and their object revisions.
func TestCommitWritesOnlyTheChangedRow(t *testing.T) {
	f := rowFixture(t, 3)
	before := objectsUnder(f.s, appRowPrefix)
	revisions := map[string]uint64{}
	for k := range before {
		revisions[k] = f.s.Object(k).Revision
	}
	rootBefore := f.s.Object(AppsKey).Revision
	managedDNSTaskCoreBegin(t, f, "extra-new", "10.80.1.40", "xn")
	if f.s.Object(AppsKey).Revision <= rootBefore {
		t.Fatal("the root did not move")
	}
	after := objectsUnder(f.s, appRowPrefix)
	moved := 0
	for k, v := range after {
		if old, ok := before[k]; !ok {
			if !strings.HasPrefix(k, appRowKey("tenant/extra-new")) {
				t.Fatal("a new object outside the new app", k)
			}
			moved++
		} else if old != v || f.s.Object(k).Revision != revisions[k] {
			t.Fatal("an unchanged row was rewritten", k)
		}
	}
	for k := range before {
		if _, ok := after[k]; !ok {
			t.Fatal("an unchanged row object was removed", k)
		}
	}
	if moved == 0 {
		t.Fatal("the new app has no row")
	}
}

// Removing an app removes its row objects and nothing else.
func TestRemovedAppDeletesItsRowObjects(t *testing.T) {
	f := rowFixture(t, 2)
	gone := appKey("tenant", "extra-0")
	before := objectsUnder(f.s, appRowPrefix)
	a, err := f.p.Apps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	entries := map[string]appEntry{}
	for key, e := range a.each() {
		if key != gone {
			entries[key] = e
		}
	}
	a.setEntries(entries)
	writes, code := f.p.appsCheckpoint(f.s, a)
	if code != state.Applied {
		t.Fatal(code)
	}
	next := permitDecodeWrites(t, f.s, AppsKey, writes)
	after := objectsUnder(next, appRowPrefix)
	for k := range before {
		_, still := after[k]
		if inGone := strings.HasPrefix(k, appRowKey(gone)); still == inGone {
			t.Fatal("wrong row objects removed", k, still)
		}
	}
	rd, revision, err := f.p.readAppsRoot(next)
	if err != nil || len(rd.root.Keys) != 2 || slices.Contains(rd.root.Keys, gone) {
		t.Fatal("root still lists the removed app", rd.root.Keys, err)
	}
	if _, err := f.p.readOnlyApps(next); err != nil {
		t.Fatal(err, revision)
	}
}

// A book restored from a snapshot reads as the book it was taken from.
func TestAppsBookSurvivesASnapshotRestore(t *testing.T) {
	f := rowFixture(t, 2)
	want, err := f.p.Apps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := state.Encode(f.s)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := state.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.p.Apps(restored)
	if err != nil {
		t.Fatal(err)
	}
	if why := sameApps(want, got); why != "" {
		t.Fatal(why)
	}
	// The next commit on the restored state writes what the original would.
	a, b := bookBytes(t, f, want), (func() []byte {
		g := *f
		g.s = restored
		return bookBytes(t, &g, got)
	})()
	if !bytes.Equal(a, b) {
		t.Fatal("the restored book would store other bytes")
	}
}

// A refused row copy refuses the write.
func TestFailedRowCopyRefusesTheWrite(t *testing.T) {
	f := rowFixture(t, 1)
	a, err := f.p.Apps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	a.lazy.failed = true
	if _, why := f.p.appsCheckpointBody(f.s, a, 0); why != "BOOK_COPY" {
		t.Fatal("a failed copy was written", why)
	}
}
