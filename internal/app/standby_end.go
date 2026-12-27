// SPDX-License-Identifier: Apache-2.0

package app

import (
	"fmt"
	"strings"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/logsub"
)

// What a standby sfcd holds off is carried out the moment standby is turned
// off, including volume work that was recorded while it waited: a request is
// accepted in standby, and the loop that carries it out starts with the node.
// The first pass after standby says what is waiting, so nothing starts as a
// surprise. The predicates below are the ones the loops themselves use, so the
// list can never name something the loop would not do.

func backupIsOpenHere(j control.VolumeBackup, node [32]byte) bool {
	return j.Binding.Source.Owner.Key == node && (j.Phase == "Reserved" || j.Phase == "Cancelling" || j.Phase == "Deleting")
}

func restoreIsOpenHere(j control.VolumeRestore, node [32]byte) bool {
	return j.Binding.Target.NodeKey == node && (j.Phase == "Reserved" || j.Phase == "Cancelling")
}

func creationIsOpenHere(j control.VolumeCreation, node [32]byte) bool {
	return j.Spec.NodeKey == node && (j.Phase == "Reserved" || j.Phase == "Creating" || j.Phase == "Cancelling")
}

func deletionIsOpenHere(w control.VolumeDeleteWork, node [32]byte) bool {
	return w.Native.Owner.Key == node
}

// openVolumeWork counts this node's volume work that is recorded and not
// finished, by kind, in a fixed order; kinds with none are left out.
func openVolumeWork(v control.Volumes, node [32]byte) []string {
	var b, rs, c, d int
	for _, j := range v.Backups() {
		if backupIsOpenHere(j, node) {
			b++
		}
	}
	for _, j := range v.Restores() {
		if restoreIsOpenHere(j, node) {
			rs++
		}
	}
	for _, j := range v.Creations() {
		if creationIsOpenHere(j, node) {
			c++
		}
	}
	for _, w := range v.Deletions() {
		if deletionIsOpenHere(w, node) {
			d++
		}
	}
	var out []string
	for _, x := range []struct {
		n    int
		what string
	}{{b, "backups"}, {rs, "restores"}, {c, "volume creations"}, {d, "volume deletions"}} {
		if x.n > 0 {
			out = append(out, fmt.Sprintf("%d %s", x.n, x.what))
		}
	}
	return out
}

// logOpenVolumeWorkOnce logs, on the first pass of the first run after standby
// (the cutover marker is still there and this sfcd is not in standby), what
// volume work this node will now carry out. It says nothing when none waits.
func (r *Runtime) logOpenVolumeWorkOnce(view cluster.View) {
	if r.standby || !r.openWorkLogged.CompareAndSwap(false, true) || !cutoverOpen(r.stateDir) {
		return
	}
	registry, err := r.controlPolicy.Volumes(view.State)
	if err != nil {
		logsub.Changed(logsub.Volume, "standby/end/volumes", "standby ended: the volume work recorded while this node waited cannot be listed (%v); it runs now", err)
		return
	}
	if open := openVolumeWork(registry, r.Identity.Public); len(open) > 0 {
		logsub.Changed(logsub.Volume, "standby/end/volumes", "standby ended: this node now carries out volume work recorded while it waited: %s", strings.Join(open, ", "))
	}
}
