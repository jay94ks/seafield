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
