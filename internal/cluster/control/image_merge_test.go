// SPDX-License-Identifier: Apache-2.0

package control

import (
	"slices"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/eventlog"
)

// The system administrator turns merging on and off per server; a cluster
// manager who is not one cannot, and an unknown server cannot be turned on.
func TestImageMergeBook(t *testing.T) {
	f := newNodeStorageFixture(t)
	m, err := f.p.ImageMerge(f.s)
	if err != nil || m.Revision != 0 || m.Enabled("node-a") || f.p.imageMergeEnabled(f.s, "node-a") {
		t.Fatal("default", m, err)
	}
	f.apply("manager", ImageMergeAction, 0, ImageMergeChange{Node: "node-a", Enabled: true}, state.Forbidden)
	f.apply("admin", ImageMergeAction, 0, ImageMergeChange{Node: "nowhere", Enabled: true}, state.NotMet)
	f.apply("admin", ImageMergeAction, 0, ImageMergeChange{Node: "../x", Enabled: true}, state.Forbidden)
	f.apply("admin", ImageMergeAction, 0, ImageMergeChange{Node: "node-a"}, state.NotMet)
	f.apply("admin", ImageMergeAction, 0, ImageMergeChange{Node: "node-a", Enabled: true}, state.Applied)
	f.apply("admin", ImageMergeAction, 0, ImageMergeChange{Node: "node-a"}, state.ConditionFailed)
	f.apply("admin", ImageMergeAction, 1, ImageMergeChange{Node: "node-a", Enabled: true}, state.NotMet)
	if m, _ = f.p.ImageMerge(f.s); m.Revision != 1 || !slices.Equal(m.On, []string{"node-a"}) || !f.p.imageMergeEnabled(f.s, "node-a") {
		t.Fatal("on", m)
	}
	if v, err := f.p.ReadImageMerge(f.s, f.sessions["admin"], 2); err != nil || !v.Valid() || v.Book.Revision != 1 {
		t.Fatal("read", v, err)
	}
	if _, err := f.p.ReadImageMerge(f.s, f.sessions["manager"], 2); err == nil {
		t.Fatal("a cluster manager who is not a system administrator read the book")
	}
	before := f.s
	f.apply("admin", ImageMergeAction, 1, ImageMergeChange{Node: "node-a"}, state.Applied)
	if m, _ = f.p.ImageMerge(f.s); m.Revision != 2 || len(m.On) != 0 {
		t.Fatal("off", m)
	}
	var kinds []string
	if err := imageMergeEvents(f.p, before, f.s, func(kind, _ string, target eventlog.Target, detail eventlog.Detail) {
		if target.Node != "node-a" || detail.Reason != "image merging off" {
			t.Fatal("event", target, detail)
		}
		kinds = append(kinds, kind)
	}); err != nil || !slices.Equal(kinds, []string{"image-merge-changed"}) {
		t.Fatal("events", kinds, err)
	}
}
