// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

func TestVolumeWorkUsesEachCurrentViewBeforeNativeDispatch(t *testing.T) {
	shared, err := state.New("anchor")
	if err != nil {
		t.Fatal(err)
	}
	r := &Runtime{controlPolicy: control.Policy{Cluster: [32]byte{1}, TrustRoot: [32]byte{2}}}
	view := cluster.View{State: shared, Local: true}
	// A blank cluster has no work. Disabled native adapters are not permission
	// to skip the next view's registry validation or reuse this empty result.
	if err := r.reconcileVolumeWork(context.Background(), view); err != nil {
		t.Fatal("blank cluster", err)
	}
	command := state.Command{Kind: state.Module, Actor: "anchor", Epoch: 1, RequestID: "invalid-volume-root", Key: control.VolumesKey, Value: "counterexample"}
	damaged, result, err := state.ApplyReduced(shared, shared.Index()+1, command, nil, func(state.State, state.Command) (map[string][]byte, state.Code) {
		return map[string][]byte{control.VolumesKey: []byte("{}")}, state.Applied
	})
	if err != nil || result.Code != state.Applied {
		t.Fatal(result, err)
	}
	if err := r.reconcileVolumeWork(context.Background(), cluster.View{State: damaged, Local: true}); !errors.Is(err, control.ErrCatalog) {
		t.Fatal("damaged current registry accepted before native dispatch", err)
	}
	if err := r.reconcileVolumeWork(context.Background(), view); err != nil {
		t.Fatal("a later view contaminated the original immutable view", err)
	}
}

// The loop skips decoding the Volumes book only after a pass with no work
// for this server, only for the same view, and never past the safety.
func TestVolumeIdleSkipsOnlyAnIdleSameView(t *testing.T) {
	var idle volumeIdle
	now := time.Now()
	if idle.skip(0, now) {
		t.Fatal("skipped before any pass")
	}
	idle.passed(7, true, now)
	if !idle.skip(7, now.Add(time.Second)) {
		t.Fatal("idle same view not skipped")
	}
	if idle.skip(8, now.Add(time.Second)) {
		t.Fatal("a new view skipped")
	}
	if idle.skip(7, now.Add(volumeIdleSafety)) {
		t.Fatal("skipped past the safety")
	}
	idle.passed(7, false, now)
	if idle.skip(7, now.Add(time.Second)) {
		t.Fatal("a pass with work skipped")
	}
}

// A pass counts work when a reconcile waits on something local: here the
// runtime's native adapters are not open yet.
func TestVolumeWorkCountsLocalWaits(t *testing.T) {
	shared, err := state.New("anchor")
	if err != nil {
		t.Fatal(err)
	}
	r := &Runtime{controlPolicy: control.Policy{Cluster: [32]byte{1}, TrustRoot: [32]byte{2}}}
	ctx, work := withVolumeWork(context.Background())
	if err := r.reconcileVolumeWork(ctx, cluster.View{State: shared, Local: true}); err != nil {
		t.Fatal(err)
	}
	if work.Load() == 0 {
		t.Fatal("waiting on closed adapters counted as idle")
	}
	noteVolumeWork(context.Background()) // outside a pass: no counter, no panic
}
