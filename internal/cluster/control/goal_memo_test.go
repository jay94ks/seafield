// SPDX-License-Identifier: Apache-2.0

package control

import (
	"reflect"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// sharedProjection is the projection the validation stages and the shared
// read projection build: its goals come from the memo.
func sharedProjection(p Policy, s state.State) (ResourceProjection, error) {
	base, err := p.Resources(s)
	if err != nil {
		return ResourceProjection{}, err
	}
	apps, err := p.readOnlyApps(s)
	if err != nil {
		return ResourceProjection{}, err
	}
	volumes, err := p.Volumes(s)
	if err != nil {
		return ResourceProjection{}, err
	}
	return p.projectResourcesShared(s, base, apps, volumes)
}

func resetGoalMemo() {
	goalMemo.Lock()
	goalMemo.entries, goalMemo.cluster = nil, [32]byte{}
	goalMemo.Unlock()
}

// The projection is the same with and without the goal memo, across a
// sequence of committed states, and the memo holds exactly one entry per live
// goal.
func TestGoalMemoProjectionMatchesAndStaysBounded(t *testing.T) {
	f, _, _ := permitDecodeFixture(t)
	check := func(step string) {
		t.Helper()
		resetGoalMemo()
		goalMemoOff.Store(true)
		want, wantErr := f.p.ProjectResources(f.s)
		goalMemoOff.Store(false)
		for pass := 0; pass < 2; pass++ { // cold, then fully memoized
			got, err := sharedProjection(f.p, f.s)
			if (err == nil) != (wantErr == nil) || !reflect.DeepEqual(got, want) {
				t.Fatalf("%s pass %d: projection differs with the memo (err %v vs %v)", step, pass, err, wantErr)
			}
			if wantErr == nil && goalMemoSize() != len(got.Goals) {
				t.Fatalf("%s pass %d: %d memo entries for %d goals", step, pass, goalMemoSize(), len(got.Goals))
			}
		}
		if wantErr == nil && len(want.Goals) == 0 {
			t.Fatalf("%s: the fixture has no goals", step)
		}
	}
	check("fixture")
	// another committed state: the DNS core report changes goals/objects
	applyDNSCoreReport(t, f, managedDNSCoreReport(t, f, f.node), state.Applied)
	check("after report")
}

// A changed object is decoded again (never served from an older entry), a
// failed decode keeps nothing, and a goal that is gone drops its entry.
func TestGoalMemoRedecodesChangedAndDropsGone(t *testing.T) {
	f, _, _ := permitDecodeFixture(t)
	resetGoalMemo()
	projection, err := sharedProjection(f.p, f.s)
	if err != nil || len(projection.Goals) < 2 {
		t.Fatal("fixture", err, len(projection.Goals))
	}
	var keys []string
	for k := range projection.Goals {
		keys = append(keys, k)
	}
	a, b := keys[0], keys[1]
	oa := f.s.Object(a)
	if g, err := decodeGoalMemo(f.p.Cluster, a, oa); err != nil || !reflect.DeepEqual(g, projection.Goals[a]) {
		t.Fatal("memoized decode differs", err)
	}
	// the other goal's value under this key and revision is not the same object
	tampered := oa
	tampered.Value = f.s.Object(b).Value
	if g, err := decodeGoalMemo(f.p.Cluster, a, tampered); err == nil && reflect.DeepEqual(g, projection.Goals[a]) {
		t.Fatal("a changed value was served from the old entry")
	}
	bumped := oa
	bumped.Revision++
	if _, err := decodeGoalMemo(f.p.Cluster, a, bumped); err != nil {
		t.Fatal(err)
	}
	// only a goal of the live set survives a prune
	pruneGoalMemo(f.p.Cluster, map[string]deployment.GoalResources{a: projection.Goals[a]})
	if goalMemoSize() != 1 {
		t.Fatalf("%d entries after pruning to one goal", goalMemoSize())
	}
}

// ProjectResources hands out owned results (callers may change them), so it
// never reads or fills the memo.
func TestOwnedProjectionNeverUsesGoalMemo(t *testing.T) {
	f, _, _ := permitDecodeFixture(t)
	resetGoalMemo()
	if _, err := f.p.ProjectResources(f.s); err != nil {
		t.Fatal(err)
	}
	if goalMemoSize() != 0 {
		t.Fatalf("%d memo entries after an owned projection", goalMemoSize())
	}
}
