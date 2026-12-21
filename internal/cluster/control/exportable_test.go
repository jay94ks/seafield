// SPDX-License-Identifier: Apache-2.0

package control

import (
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// The exportable setting starts off, commits only behind its feature, only
// from a system administrator and with the revision it was read at, and every
// change leaves an exportable-changed event.
func TestSetExportable(t *testing.T) {
	f := newNodeStorageFixture(t)
	if f.p.Exportable(f.s) {
		t.Fatal("exportable before anyone turned it on")
	}
	own, err := commandFeatures(UserOperation{Change: Change{Action: ExportableAction}})
	if err != nil || own.Empty() {
		t.Fatal("set-exportable names no feature", own, err)
	}
	// A build that lacks the feature cannot commit it.
	f.apply("admin", ExportableAction, 0, access.ExportPolicyChange{On: true}, state.Forbidden)
	f.features = own
	// Only a system administrator.
	f.apply("manager", ExportableAction, 0, access.ExportPolicyChange{On: true}, state.Forbidden)
	if f.p.Exportable(f.s) {
		t.Fatal("a manager turned it on")
	}
	before := f.s
	command := f.apply("admin", ExportableAction, 0, access.ExportPolicyChange{On: true}, state.Applied)
	if !f.p.Exportable(f.s) {
		t.Fatal("not on after the change")
	}
	events, err := f.p.ProjectEvents(before, f.s, command, state.Result{Code: state.Applied, Index: f.s.Index()})
	if err != nil || len(events) != 1 || events[0].Kind != "exportable-changed" || events[0].Scope != "cluster" || !strings.Contains(events[0].Detail.Reason, "on") {
		t.Fatal("exportable-changed event", events, err)
	}
	// A stale revision is refused and changes nothing.
	f.apply("admin", ExportableAction, 0, access.ExportPolicyChange{On: false}, state.ConditionFailed)
	if !f.p.Exportable(f.s) {
		t.Fatal("a stale change turned it off")
	}
	c, _ := f.p.Catalog(f.s)
	rev := c.Export().Revision
	if rev == 0 {
		t.Fatal("no revision after the change")
	}
	f.apply("admin", ExportableAction, rev, access.ExportPolicyChange{On: false}, state.Applied)
	if f.p.Exportable(f.s) {
		t.Fatal("still on after turning it off")
	}
	_ = buildinfo.Own
}
