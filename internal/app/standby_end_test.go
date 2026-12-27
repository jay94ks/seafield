// SPDX-License-Identifier: Apache-2.0

package app

import (
	"testing"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
)

// The listing and the loops share these predicates: a job is open here only on
// its own node and only in the phases the loop acts on.
func TestOpenVolumeWorkPredicatesFollowTheLoops(t *testing.T) {
	me, other := [32]byte{1}, [32]byte{2}
	var b control.VolumeBackup
	b.Binding.Source.Owner.Key = me
	for phase, want := range map[string]bool{"Reserved": true, "Cancelling": true, "Deleting": true, "Completed": false, "": false} {
		b.Phase = phase
		if got := backupIsOpenHere(b, me); got != want {
			t.Errorf("backup %q: %v", phase, got)
		}
		if backupIsOpenHere(b, other) {
			t.Errorf("backup %q of another node is open here", phase)
		}
	}
	var r control.VolumeRestore
	r.Binding.Target.NodeKey = me
	for phase, want := range map[string]bool{"Reserved": true, "Cancelling": true, "Deleting": false, "Completed": false} {
		r.Phase = phase
		if got := restoreIsOpenHere(r, me); got != want {
			t.Errorf("restore %q: %v", phase, got)
		}
	}
	var c control.VolumeCreation
	c.Spec.NodeKey = me
	for phase, want := range map[string]bool{"Reserved": true, "Creating": true, "Cancelling": true, "Ready": false} {
		c.Phase = phase
		if got := creationIsOpenHere(c, me); got != want {
			t.Errorf("creation %q: %v", phase, got)
		}
	}
	var d control.VolumeDeleteWork
	d.Native.Owner.Key = me
	if !deletionIsOpenHere(d, me) || deletionIsOpenHere(d, other) {
		t.Error("a deletion is open on its owner only")
	}
}

// Only the first pass of a run that is not standby, while the cutover marker is
// there, says anything; standby itself and every later pass stay quiet.
func TestTheEndOfStandbyIsSaidOnceAndOnlyAfterStandby(t *testing.T) {
	dir := t.TempDir()
	in := &Runtime{standby: true, stateDir: dir}
	in.logOpenVolumeWorkOnce(cluster.View{})
	if in.openWorkLogged.Load() {
		t.Fatal("a standby sfcd said that standby ended")
	}
	after := &Runtime{stateDir: dir}
	after.logOpenVolumeWorkOnce(cluster.View{})
	if !after.openWorkLogged.Load() {
		t.Fatal("the first pass after standby did not look")
	}
	if after.openWorkLogged.CompareAndSwap(false, true) {
		t.Fatal("a second pass would say it again")
	}
}

func TestNoOpenVolumeWorkIsListedAsNothing(t *testing.T) {
	if got := openVolumeWork(control.Volumes{}, [32]byte{1}); len(got) != 0 {
		t.Fatalf("listed %v", got)
	}
}
