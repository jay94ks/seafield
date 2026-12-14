// SPDX-License-Identifier: Apache-2.0

package control

import (
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

// The memoized answer equals a fresh walk at the same state, and a new
// committed state is never answered from the old one.
func TestNodeActivityMemoMatchesFreshWalkAndFollowsState(t *testing.T) {
	f := newBackupCore(t)
	owner := f.p.TrustRoot
	fresh, err := f.p.nodeActivity(f.s, owner)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		got, err := f.p.NodeActivity(f.s, owner)
		if err != nil || got != fresh {
			t.Fatalf("memoized %v err %v, fresh %v", got, err, fresh)
		}
	}
	f.apply("reserve-writer", "acquire-volume", f.core().Revision(), VolumeAcquire{Scope: f.scope, Consumer: "writer", Generation: 9, Writable: true}, state.Applied)
	want, err := f.p.nodeActivity(f.s, owner)
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.p.NodeActivity(f.s, owner)
	if err != nil || got != want {
		t.Fatalf("after a change: memoized %v err %v, fresh %v", got, err, want)
	}
	if got == fresh {
		t.Fatal("test change did not alter the activity")
	}
}
