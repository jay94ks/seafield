// SPDX-License-Identifier: Apache-2.0

package reconcile

import "testing"

// A detached lease stays held, through a journal round trip too, but leaves the
// capacity free.
func TestDetachedLeaseHoldsNoCapacity(t *testing.T) {
	leases, err := NewLeases(1, 1)
	if err != nil {
		t.Fatal(err)
	}
	first, err := leases.Acquire()
	if err != nil {
		t.Fatal(err)
	}
	if err = leases.Detach(first); err != nil {
		t.Fatal(err)
	}
	restored, err := RestoreLeases(leases.Checkpoint())
	if err != nil {
		t.Fatal(err)
	}
	if restored.Busy() != 0 || restored.Count() != 1 {
		t.Fatal("busy and held", restored.Busy(), restored.Count())
	}
	second, err := restored.Acquire()
	if err != nil {
		t.Fatal("capacity was not freed", err)
	}
	restored.Drain()
	if err = restored.Release(second); err != nil {
		t.Fatal(err)
	}
	if restored.CanRetire() {
		t.Fatal("retired while the detached lease is held")
	}
	if err = restored.Release(first); err != nil || !restored.CanRetire() {
		t.Fatal("release of a detached lease", err)
	}
}
