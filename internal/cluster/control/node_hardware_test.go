// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/json"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload"
	"github.com/jay94ks/seafield/internal/workload/membudget"
)

func nodeHardwareReport(t *testing.T, f *backupCoreFixture, key ed25519.PrivateKey, r NodeHardwareReport, strip bool) (state.Command, state.Code) {
	t.Helper()
	r.Schema, r.Cluster = 1, f.p.Cluster
	r.Reporter = [32]byte(key.Public().(ed25519.PublicKey))
	r.Epoch = f.s.ModuleEpoch()
	r.RootRevision = f.s.Object(NodeHardwareKey).Revision
	r.Signature = ed25519.Sign(key, NodeHardwareReportBytes(r))
	cmd, err := r.Command()
	if err != nil {
		t.Fatal(err)
	}
	if strip {
		cmd.Features = buildinfo.Features{}
	}
	next, result, err := state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
	if err == nil && result.Code == state.Applied {
		f.s = next
	}
	return cmd, result.Code
}

func TestNodeHardwareBook(t *testing.T) {
	f := nodeShellCore(t)
	const gib = 1 << 30
	if b, err := f.p.NodeHardwareBook(f.s); err != nil || len(b.Nodes) != 0 {
		t.Fatal("a fresh cluster has no rows", b, err)
	}
	if _, code := nodeHardwareReport(t, f, f.node, NodeHardwareReport{Node: "node-a", At: 5, RAM: 8 * gib, Swap: 4 * gib}, true); code == state.Applied {
		t.Fatal("a report without the feature was applied")
	}
	if _, code := nodeHardwareReport(t, f, f.node, NodeHardwareReport{Node: "node-a", At: 5, RAM: 8 * gib, Swap: 4 * gib}, false); code != state.Applied {
		t.Fatal("report refused", code)
	}
	b, _ := f.p.NodeHardwareBook(f.s)
	if h, ok := b.Host("node-a"); !ok || h.RAM != 8*gib || h.Swap != 4*gib {
		t.Fatal(b)
	}
	// The same values again change nothing (written only on change).
	if _, code := nodeHardwareReport(t, f, f.node, NodeHardwareReport{Node: "node-a", At: 6, RAM: 8 * gib, Swap: 4 * gib}, false); code == state.Applied {
		t.Fatal("an unchanged report was applied")
	}
	// A change replaces the row; an older one is refused.
	if _, code := nodeHardwareReport(t, f, f.node, NodeHardwareReport{Node: "node-a", At: 7, RAM: 8 * gib, Swap: 8 * gib}, false); code != state.Applied {
		t.Fatal("changed report refused", code)
	}
	if _, code := nodeHardwareReport(t, f, f.node, NodeHardwareReport{Node: "node-a", At: 3, RAM: 4 * gib}, false); code == state.Applied {
		t.Fatal("an older report was applied")
	}
	b, _ = f.p.NodeHardwareBook(f.s)
	if h, _ := b.Host("node-a"); h.Swap != 8*gib || len(b.Nodes) != 1 {
		t.Fatal(b)
	}
	// Only the node's own key may report for it.
	other := ed25519.NewKeyFromSeed(make([]byte, 32))
	if _, code := nodeHardwareReport(t, f, other, NodeHardwareReport{Node: "node-a", At: 9, RAM: gib}, false); code == state.Applied {
		t.Fatal("another key reported for the node")
	}
}

// A node that committed its hardware is planned against the budget derived
// from it (membudget.Derive); one that did not keeps what it had.
func TestPlanningUsesCommittedHardware(t *testing.T) {
	f := nodeShellCore(t)
	const gib = 1 << 30
	before, err := f.p.PlanningResources(f.s, "admin", "tenant")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := before.Budgets["node-a"]; ok || before.Nodes["node-a"].Capacity.Memory == 0 {
		t.Fatal("a node without a record has a budget")
	}
	if _, code := nodeHardwareReport(t, f, f.node, NodeHardwareReport{Node: "node-a", At: 5, RAM: 8 * gib, Swap: 4 * gib}, false); code != state.Applied {
		t.Fatal(code)
	}
	after, err := f.p.PlanningResources(f.s, "admin", "tenant")
	if err != nil {
		t.Fatal(err)
	}
	want := membudget.Derive(membudget.Host{RAM: 8 * gib, Swap: 4 * gib}, membudget.Overrides{})
	// The budget is only data until a plan names the feature.
	nb, ok := after.Budgets["node-a"]
	if !ok || nb.RAM != want.RAM || nb.Swap != want.Swap {
		t.Fatalf("budget %+v, want %d %d", nb, want.RAM, want.Swap)
	}
	if after.Nodes["node-a"].Capacity.Memory != before.Nodes["node-a"].Capacity.Memory || after.Nodes["node-a"].SwapBudget != 0 {
		t.Fatal("rows changed the verdict of a plan that does not name the feature")
	}
	after.Features = map[string]bool{deployment.FeatureMemoryBudget: true}
	if n := after.WithBudgets().Nodes["node-a"]; n.Capacity.Memory != want.RAM || n.SwapBudget != want.Swap {
		t.Fatalf("capacity %d swap %d, want %d %d", n.Capacity.Memory, n.SwapBudget, want.RAM, want.Swap)
	}
	// An administrator's node quota caps the budget: its swap is the swap
	// budget (it was stored and shown before, now it is enforced), and its
	// memory without the swap part caps the RAM budget.
	f.apply("admin-limit", "set-node-quota", 0, tenancy.NodeLimit{Node: "node-a", Capacity: workload.Resources{CPU: 6e9, Memory: 3 * gib}, Swap: gib, Networks: 16, MaxConsumers: 64, PacketQueuePackets: 256, PacketQueueBytes: 512 << 10}, state.Applied)
	capped, err := f.p.PlanningResources(f.s, "admin", "tenant")
	if err != nil {
		t.Fatal(err)
	}
	if nb := capped.Budgets["node-a"]; nb.Swap != gib || nb.RAM > 2*gib {
		t.Fatalf("quota did not cap the budget: %+v", nb)
	}
}

// The node's reserve and workload swap from node.yaml reach the planner through
// its committed row: the planner budget is the one the node derives from the
// same row (membudget.Merge + Derive), the feature gates the fields, and the
// same values again write nothing.
func TestPlanningUsesNodeMemoryOverrides(t *testing.T) {
	f := nodeShellCore(t)
	const gib = 1 << 30
	report := NodeHardwareReport{Node: "node-a", At: 5, RAM: 8 * gib, Swap: 4 * gib, Reserve: 3 * gib, WorkloadSwap: gib}
	// A command that does not name node-memory-overrides cannot carry them.
	cmd, _ := report.Command()
	if !cmd.Uses(buildinfo.From(buildinfo.AppNodeMemoryOverridesV1)) {
		t.Fatal("overrides without the feature in the command")
	}
	plain := report
	plain.Reserve, plain.WorkloadSwap = 0, 0
	if c, _ := plain.Command(); c.Uses(buildinfo.From(buildinfo.AppNodeMemoryOverridesV1)) {
		t.Fatal("a report with no overrides names the feature (old rows keep their meaning)")
	}
	if _, code := nodeHardwareReport(t, f, f.node, report, true); code == state.Applied {
		t.Fatal("overrides applied without the feature")
	}
	if _, code := nodeHardwareReport(t, f, f.node, report, false); code != state.Applied {
		t.Fatal("report with overrides refused", code)
	}
	book, _ := f.p.NodeHardwareBook(f.s)
	row, _ := book.Row("node-a")
	if row.Reserve != 3*gib || row.WorkloadSwap != gib {
		t.Fatal(row)
	}
	got, err := f.p.PlanningResources(f.s, "admin", "tenant")
	if err != nil {
		t.Fatal(err)
	}
	// The node derives from the same row and the same quota merge.
	want := membudget.Derive(membudget.Host{RAM: 8 * gib, Swap: 4 * gib}, membudget.Merge(row.Overrides(), membudget.Overrides{}))
	if nb := got.Budgets["node-a"]; nb.RAM != want.RAM || nb.Swap != want.Swap || want.Reserve != 3*gib || want.Swap != gib {
		t.Fatalf("planner budget %+v, node budget %+v", nb, want)
	}
	// Idle: the same values again are not a write (R14).
	before := f.s.Object(NodeHardwareKey).Revision
	if _, code := nodeHardwareReport(t, f, f.node, NodeHardwareReport{Node: "node-a", At: 6, RAM: 8 * gib, Swap: 4 * gib, Reserve: 3 * gib, WorkloadSwap: gib}, false); code == state.Applied || f.s.Object(NodeHardwareKey).Revision != before {
		t.Fatal("unchanged overrides wrote the book")
	}
	// Out-of-range values are not a valid report.
	if _, code := nodeHardwareReport(t, f, f.node, NodeHardwareReport{Node: "node-a", At: 7, RAM: 8 * gib, Swap: 4 * gib, Reserve: 5 * gib}, false); code == state.Applied {
		t.Fatal("a reserve above half of RAM was applied")
	}
}

// Both the planner and the node take a row's overrides only while it was signed
// by the node's current key (after a key rotation they stop until it reports
// again).
func TestNodeHardwareOverridesNeedTheCurrentOwner(t *testing.T) {
	const gib = 1 << 30
	owner, other := [32]byte{1}, [32]byte{2}
	b := NodeHardwareBook{Nodes: []NodeHardware{{Node: "node-a", Owner: owner, RAM: 8 * gib, Swap: 4 * gib, At: 1, Reserve: 2 * gib, WorkloadSwap: gib}}}
	if o := b.OverridesFor("node-a", owner); o.Reserve != 2*gib || o.Swap != gib {
		t.Fatal("current key lost its overrides", o)
	}
	if o := b.OverridesFor("node-a", other); o != (membudget.Overrides{}) {
		t.Fatal("a rotated key still gets the old row's overrides", o)
	}
	if o := b.OverridesFor("node-b", owner); o != (membudget.Overrides{}) {
		t.Fatal("a node without a row got overrides", o)
	}
}

// The resolver judges a hardware report on the state, not on a stored result:
// a fresh report is admitted, and the same report read after it committed is
// admitted again (its commit is then refused as unchanged), never "already
// applied, so skip the checks". A forged one is refused either way.
func TestResolveNodeHardwareReportJudgesTheState(t *testing.T) {
	f := nodeShellCore(t)
	const gib = 1 << 30
	r := NodeHardwareReport{Schema: 1, Cluster: f.p.Cluster, Node: "node-a", At: 5, RAM: 8 * gib, Swap: 4 * gib, Epoch: f.s.ModuleEpoch()}
	r.Reporter = [32]byte(f.node.Public().(ed25519.PublicKey))
	r.RootRevision = f.s.Object(NodeHardwareKey).Revision
	r.Signature = ed25519.Sign(f.node, NodeHardwareReportBytes(r))
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.p.ResolveNodeHardwareReport(f.s, r.Reporter, raw); err != nil {
		t.Fatal("a fresh report was refused", err)
	}
	if _, code := nodeHardwareReport(t, f, f.node, NodeHardwareReport{Node: "node-a", At: 5, RAM: 8 * gib, Swap: 4 * gib}, false); code != state.Applied {
		t.Fatal("report refused", code)
	}
	if _, err = f.p.ResolveNodeHardwareReport(f.s, r.Reporter, raw); err != nil {
		t.Fatal("the committed report was refused at resolve", err)
	}
	forged := r
	forged.RAM++
	raw, _ = json.Marshal(forged)
	if _, err = f.p.ResolveNodeHardwareReport(f.s, r.Reporter, raw); err == nil {
		t.Fatal("a report with a bad signature was admitted")
	}
}
