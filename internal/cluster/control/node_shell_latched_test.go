// SPDX-License-Identifier: Apache-2.0

package control

import (
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// Without node-shell-ready-on-change-v1 a readiness older than
// NodeShellReportMaxAge refuses the open; a Latched one (written once, on
// change) does not age. Latched without the feature is Invalid.
func TestNodeShellLatchedReadinessDoesNotAge(t *testing.T) {
	for _, latched := range []bool{false, true} {
		f := nodeShellCore(t)
		b, _ := f.p.NodeShells(f.s)
		f.apply("shell-enable-node-a", "set-node-shell-node", b.Policy.Revision, NodeShellNodeChange{Node: "node-a", Shell: "on"}, state.Applied)
		cmd := nodeShellOwnerReport(t, f, f.node, NodeShellReport{Node: "node-a", Kind: "ready", Ready: true, At: 2, Latched: latched}, state.Applied)
		if got := cmd.Uses(buildinfo.From(buildinfo.MemberNodeShellReadyOnChangeV1)); got != latched {
			t.Fatal("report feature", latched, got)
		}
		op, _, _ := nodeShellApply(t, f, f.session, f.admin, "admin-open", "open-node-shell", 0, NodeShellOpen{Node: "node-a", Cols: 80, Rows: 24}, 2, state.Applied)
		if err := f.p.CheckNodeShellOpen(f.s, op, 2); err != nil {
			t.Fatal("fresh readiness refused", latched, err)
		}
		later := 2 + NodeShellReportMaxAge + 1
		err := f.p.CheckNodeShellOpen(f.s, op, later)
		if latched && err != nil {
			t.Fatal("latched readiness aged out", err)
		}
		if !latched && !errors.Is(err, ErrNodeShellNotReady) {
			t.Fatal("old readiness opened without the feature", err)
		}
	}
}

func TestNodeShellLatchedReportNeedsItsFeature(t *testing.T) {
	f := nodeShellCore(t)
	b, _ := f.p.NodeShells(f.s)
	f.apply("shell-enable-node-a", "set-node-shell-node", b.Policy.Revision, NodeShellNodeChange{Node: "node-a", Shell: "on"}, state.Applied)
	report := NodeShellReport{Node: "node-a", Kind: "ready", Ready: true, At: 2, Latched: true}
	cmd := nodeShellOwnerReport(t, f, f.node, report, state.Applied)
	cmd.Features = buildinfo.Features{}
	if _, code := f.p.Reduce(f.s, cmd); code != state.Invalid && code != state.Forbidden {
		t.Fatal("a latched report without its feature must be refused, got", code)
	}
	if (NodeShellReport{Kind: "opened", SessionID: "s", Latched: true}).validProof(f.p.Cluster) {
		t.Fatal("only a ready report may be latched")
	}
}
