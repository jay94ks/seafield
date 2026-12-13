// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"encoding/json"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/identity"
)

// An inbound TUN path check must not build the resource projection (or the
// managed tunnel views) again for the same committed state: at vps-1 one
// projection per check was ~40% of sfcd's allocations (heap 2026-12-12).
func TestTunnelPathChecksBuildTheProjectionOnceForOneState(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	root := t.TempDir()
	admin, err := identity.Create(filepath.Join(root, "admin"))
	if err != nil {
		t.Fatal(err)
	}
	defer state.PauseObjectReadTraceForTest()() // a traced state never hits a memo
	m := newManagedVoters(t, ctx, filepath.Join(root, "cluster"), admin, 1)
	node := m.Nodes[0]
	tr := &tunnelRuntime{r: node}
	scope, err := json.Marshal(tunnelScope{Schema: 1, Network: "00"})
	if err != nil {
		t.Fatal(err)
	}
	// The node keeps committing in the background: judge only an attempt in
	// which the state index did not move.
	for attempt := 0; attempt < 20; attempt++ {
		view, err := node.Engine().Read(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		// warm: the first check at a state may build it once
		if _, _, err = tr.routePathWork(view, scope); err != nil {
			t.Fatal(err)
		}
		first, err := node.tunnelViews(view.State)
		if err != nil {
			t.Fatal(err)
		}
		before := control.ProjectionBuilds()
		same := true
		for i := 0; i < 50; i++ {
			if _, _, err = tr.routePathWork(view, scope); err != nil {
				t.Fatal(err)
			}
			again, err := node.tunnelViews(view.State)
			if err != nil {
				t.Fatal(err)
			}
			same = same && reflect.ValueOf(again).Pointer() == reflect.ValueOf(first).Pointer()
		}
		built := control.ProjectionBuilds() - before
		if now, err := node.Engine().Read(ctx, false); err != nil || now.State.Index() != view.State.Index() {
			time.Sleep(200 * time.Millisecond)
			continue
		}
		if built != 0 || !same {
			t.Fatalf("50 path checks at one state: %d projections built, tunnel views reused=%v", built, same)
		}
		return
	}
	t.Skip("the state never held still long enough to judge")
}
