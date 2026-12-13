// SPDX-License-Identifier: Apache-2.0

package control

import (
	"reflect"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

// The shared projection is reused for the same exact tree and Policy, is
// the same as an owned ProjectResources, and is computed again once the
// tree or Policy differs.
func TestReadOnlyProjectionReusesSameTreeOnly(t *testing.T) {
	f, _, _ := permitDecodeFixture(t)
	projectionReads.Store(nil)
	first, err := f.p.readOnlyProjection(f.s)
	if err != nil {
		t.Fatal(err)
	}
	again, err := f.p.readOnlyProjection(f.s)
	if err != nil || again != first {
		t.Fatal("same tree not reused", err)
	}
	owned, err := f.p.ProjectResources(f.s)
	if err != nil || !reflect.DeepEqual(owned, *first) {
		t.Fatal("shared projection differs from an owned one", err)
	}
	other := f.p
	other.Genesis.ID = "another-genesis"
	if p, err := other.readOnlyProjection(f.s); err == nil && p == first {
		t.Fatal("another Policy reused the projection")
	}
	applyDNSCoreReport(t, f, managedDNSCoreReport(t, f, f.node), state.Applied)
	if changed, err := f.p.readOnlyProjection(f.s); err != nil || changed == first {
		t.Fatal("changed tree reused the old projection", err)
	}
}

// BorrowedProjection is the shared projection by value: same content as an
// owned one, and repeated reads of one state build it once.
func TestBorrowedProjectionBuildsOncePerState(t *testing.T) {
	f, _, _ := permitDecodeFixture(t)
	projectionReads.Store(nil)
	first, err := f.p.BorrowedProjection(f.s)
	if err != nil {
		t.Fatal(err)
	}
	before := ProjectionBuilds()
	for i := 0; i < 20; i++ {
		again, err := f.p.BorrowedProjection(f.s)
		if err != nil || !reflect.DeepEqual(again, first) {
			t.Fatal("borrowed projection differs", err)
		}
	}
	if n := ProjectionBuilds() - before; n != 0 {
		t.Fatalf("%d projections built for 20 reads of one state", n)
	}
	owned, err := f.p.ProjectResources(f.s)
	if err != nil || !reflect.DeepEqual(owned, first) {
		t.Fatal("borrowed projection differs from an owned one", err)
	}
}
