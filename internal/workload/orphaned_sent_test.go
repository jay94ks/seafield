// SPDX-License-Identifier: Apache-2.0

package workload

import (
	"crypto/sha256"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/reconcile"
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
	contract "github.com/jay94ks/seafield/lifecycle/v1"
)

// The orphan rule (also asked for a Start with Volumes once it did not
// start): only a Start this process did not send, 5 minutes after it
// opened, on the same native and StartedAt, and not running.
func TestOrphanedSentWaitsAndKeepsIdentity(t *testing.T) {
	started := "2026-11-24T00:00:00Z"
	target := contract.Target{Service: "go", TaskKey: "task", NativeID: strings.Repeat("d", 64), Owner: strings.Repeat("a", 64), OwnerBoot: strings.Repeat("b", 64), Generation: 1, Revision: 1, StartedAt: started}
	control, err := checker.NewRequestedContainerControl(strings.Repeat("c", 64), sha256.Sum256([]byte("start")), target, checker.StartContainer)
	if err != nil {
		t.Fatal(err)
	}
	if control, err = control.Dispatch(checker.StartContainer); err != nil {
		t.Fatal(err)
	}
	view := checker.ControlView{NativeID: target.NativeID, StartedAt: started}
	m := &Manager{opened: time.Now()}
	if m.orphanedSent(control, view) {
		t.Fatal("settled before 5 minutes")
	}
	m.opened = time.Now().Add(-2 * orphanSentAfter)
	if !m.orphanedSent(control, view) {
		t.Fatal("old sent Start not settled")
	}
	for _, v := range []checker.ControlView{
		{NativeID: target.NativeID, StartedAt: "2026-11-24T00:05:00Z"},
		{NativeID: strings.Repeat("e", 64), StartedAt: started},
		{NativeID: target.NativeID, StartedAt: started, Running: true},
	} {
		if m.orphanedSent(control, v) {
			t.Fatal("settled a changed or running native", v)
		}
	}
	m.markSent(control)
	if m.orphanedSent(control, view) {
		t.Fatal("settled a Start this process sent")
	}
}

// A volume Start whose bindings no longer describe it is decided by the
// container: a new StartedAt ran it, the orphan rule drops it, else wait.
func TestLostVolumeStartDecidesFromTheContainer(t *testing.T) {
	started := "2026-11-24T00:00:00Z"
	target := contract.Target{Service: "go", TaskKey: "task", NativeID: strings.Repeat("d", 64), Owner: strings.Repeat("a", 64), OwnerBoot: strings.Repeat("b", 64), Generation: 1, Revision: 1, StartedAt: started}
	control, err := checker.NewRequestedContainerControl(strings.Repeat("c", 64), sha256.Sum256([]byte("start")), target, checker.StartContainer)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		native, startedAt string
		orphaned          bool
		want              reconcile.Outcome
	}{
		{target.NativeID, "2026-11-24T00:05:00Z", false, reconcile.EffectApplied},
		{target.NativeID, "2026-11-24T00:05:00Z", true, reconcile.EffectApplied},
		{target.NativeID, started, true, reconcile.EffectNotApplied},
		{target.NativeID, started, false, reconcile.EffectUnknown},
		{target.NativeID, "", false, reconcile.EffectUnknown},
		{strings.Repeat("e", 64), "2026-11-24T00:05:00Z", false, reconcile.EffectUnknown},
	} {
		if got := lostVolumeStart(control, c.native, c.startedAt, c.orphaned); got != c.want {
			t.Fatal(c, got)
		}
	}
	m := &Manager{}
	m.holdSent(control, "recover", reconcile.ErrPending)
	first := m.held[sentKey(control)]
	m.holdSent(control, "recover", reconcile.ErrPending)
	if len(m.held) != 1 || m.held[sentKey(control)] != first {
		t.Fatal(m.held)
	}
	if sent, err := control.Dispatch(checker.StartContainer); err != nil {
		t.Fatal(err)
	} else if m.holdSent(sent, "recover", reconcile.ErrPending); m.held[sentKey(sent)] == first {
		t.Fatal("a changed phase was not logged again", m.held)
	}
}
