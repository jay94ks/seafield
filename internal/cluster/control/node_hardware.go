// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/workload/membudget"
)

// NodeHardwareKey is the book of what each node has: its RAM and swap. The
// planner needs them to apply the workload memory budget by the same rule
// the node does (membudget.Derive); they are measurements only the node
// knows, so the node signs and commits them, and only when they change
// (R14). A node with no row keeps the behaviour it had without the book.
const NodeHardwareKey = "control/node-hardware"

const maxNodeHardware = 4096

// NodeHardware is one node's committed row.
type NodeHardware struct {
	Node      string
	Owner     [32]byte
	RAM, Swap uint64
	At        uint64
	// Reserve and WorkloadSwap are node.yaml memory.reserve and
	// memory.workloadSwap in bytes (0: derive). Only with
	// buildinfo.AppNodeMemoryOverridesV1; an older row keeps its meaning.
	Reserve, WorkloadSwap uint64 `json:",omitempty"`
}

// NodeHardwareBook is the NodeHardwareKey checkpoint.
type NodeHardwareBook struct {
	Schema   uint8
	Cluster  [32]byte
	Revision uint64
	Nodes    []NodeHardware `json:",omitempty"`
}

// host is the row as membudget input.
func (b NodeHardware) host() membudget.Host { return membudget.Host{RAM: b.RAM, Swap: b.Swap} }

// Overrides are the node's own memory overrides in the row, for membudget.Merge.
func (b NodeHardware) Overrides() membudget.Overrides {
	return membudget.Overrides{Reserve: b.Reserve, Swap: b.WorkloadSwap}
}

// OverridesFor are node's own memory overrides in its row, only while the row
// was signed by owner, the node's current key: after a key rotation the old
// row's values stop counting until the node reports again. The planner and the
// node both call it, so they use the same rule.
func (b NodeHardwareBook) OverridesFor(node string, owner [32]byte) membudget.Overrides {
	if row, ok := b.Row(node); ok && row.Owner == owner {
		return row.Overrides()
	}
	return membudget.Overrides{}
}

// Row returns node's row.
func (b NodeHardwareBook) Row(node string) (NodeHardware, bool) {
	for _, r := range b.Nodes {
		if r.Node == node {
			return r, true
		}
	}
	return NodeHardware{}, false
}

// Host is the hardware of node, or false when it committed none.
func (b NodeHardwareBook) Host(node string) (membudget.Host, bool) {
	r, ok := b.Row(node)
	return r.host(), ok
}

// NodeHardwareBook reads the book.
func (p Policy) NodeHardwareBook(s state.State) (NodeHardwareBook, error) {
	out := NodeHardwareBook{Schema: 1, Cluster: p.Cluster}
	raw, revision, err := readCheckpoint(s, NodeHardwareKey, p.Cluster, p.TrustRoot)
	if err != nil || raw == nil {
		return out, err
	}
	if canonical(raw, &out) != nil || out.Schema != 1 || out.Cluster != p.Cluster || out.Revision != revision || len(out.Nodes) > maxNodeHardware {
		return out, ErrCatalog
	}
	for i, r := range out.Nodes {
		if !lifecycle.ValidID(r.Node) || r.Owner == ([32]byte{}) || r.RAM == 0 || r.At == 0 || r.Reserve > r.RAM/2 || r.WorkloadSwap > r.Swap || i > 0 && out.Nodes[i-1].Node >= r.Node {
			return out, ErrCatalog
		}
	}
	return out, nil
}

// NodeHardwareReport is a node's signed statement of its RAM and swap.
type NodeHardwareReport struct {
	Schema                  uint8
	Cluster, Reporter       [32]byte
	Node                    string
	Epoch, RootRevision, At uint64
	RAM, Swap               uint64
	Reserve, WorkloadSwap   uint64 `json:",omitempty"`
	Signature               []byte
}

// NodeHardwareReportBytes is what the reporter signs.
func NodeHardwareReportBytes(r NodeHardwareReport) []byte {
	r.Signature = nil
	raw, _ := json.Marshal(r)
	return append([]byte("sfc-node-hardware-report-1\x00"), raw...)
}

func (r NodeHardwareReport) validProof(cluster [32]byte) bool {
	return r.Schema == 1 && r.Cluster == cluster && r.Reporter != ([32]byte{}) && lifecycle.ValidID(r.Node) && r.Epoch != 0 && r.At != 0 && r.RAM != 0 && r.Reserve <= r.RAM/2 && r.WorkloadSwap <= r.Swap &&
		ed25519.Verify(r.Reporter[:], NodeHardwareReportBytes(r), r.Signature)
}

// Command is the report as a Raft command. It carries the feature: a node
// that does not know the book must never see it.
func (r NodeHardwareReport) Command() (state.Command, error) {
	raw, err := json.Marshal(r)
	if err != nil {
		return state.Command{}, err
	}
	c := state.Command{Kind: state.ModuleReport, Actor: "node/" + hex.EncodeToString(r.Reporter[:]), Epoch: r.Epoch, Key: NodeHardwareKey, Expected: r.RootRevision, Value: string(raw)}
	c.Features, _ = buildinfo.NewFeatures(buildinfo.AppWorkloadMemoryBudgetV1)
	if r.Reserve != 0 || r.WorkloadSwap != 0 {
		c.Features, _ = buildinfo.NewFeatures(buildinfo.AppWorkloadMemoryBudgetV1, buildinfo.AppNodeMemoryOverridesV1)
	}
	c.RequestID = state.ReportRequestID(c)
	_, err = state.EncodeCommand(c)
	return c, err
}

func (p Policy) nodeHardwareReport(s state.State, c state.Command) (NodeHardwareReport, error) {
	var r NodeHardwareReport
	if c.Kind != state.ModuleReport || c.Key != NodeHardwareKey || canonical([]byte(c.Value), &r) != nil || !r.validProof(p.Cluster) || r.Epoch != s.ModuleEpoch() {
		return r, access.ErrDenied
	}
	want, err := r.Command()
	if err != nil || want.Actor != c.Actor || want.RequestID != c.RequestID || want.Value != c.Value || want.Expected != c.Expected {
		return r, access.ErrDenied
	}
	owner, err := p.nodeOwner(s, r.Node)
	if err != nil || owner != r.Reporter {
		return r, access.ErrDenied
	}
	return r, nil
}

// ResolveNodeHardwareReport turns a node's report into its command.
func (p Policy) ResolveNodeHardwareReport(s state.State, caller [32]byte, raw []byte) (state.Command, error) {
	var r NodeHardwareReport
	if canonical(raw, &r) != nil || r.Reporter != caller {
		return state.Command{}, access.ErrDenied
	}
	cmd, err := r.Command()
	if err != nil {
		return cmd, err
	}
	if _, ok := s.LookupResult(cmd); ok {
		if !r.validProof(p.Cluster) {
			return cmd, access.ErrDenied
		}
		return cmd, nil
	}
	_, err = p.nodeHardwareReport(s, cmd)
	return cmd, err
}

func (p Policy) reduceNodeHardware(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	if cmd.Kind != state.ModuleReport || !cmd.Uses(buildinfo.From(buildinfo.AppWorkloadMemoryBudgetV1)) {
		return nil, state.Invalid
	}
	r, err := p.nodeHardwareReport(s, cmd)
	if err != nil {
		return nil, state.Forbidden
	}
	b, err := p.NodeHardwareBook(s)
	if err != nil || b.Revision == ^uint64(0) {
		return nil, state.Invalid
	}
	if (r.Reserve != 0 || r.WorkloadSwap != 0) && !cmd.Uses(buildinfo.From(buildinfo.AppNodeMemoryOverridesV1)) {
		return nil, state.Invalid
	}
	row := NodeHardware{Node: r.Node, Owner: r.Reporter, RAM: r.RAM, Swap: r.Swap, At: r.At, Reserve: r.Reserve, WorkloadSwap: r.WorkloadSwap}
	if old, ok := b.Row(r.Node); ok {
		if old.Owner == row.Owner && old.RAM == row.RAM && old.Swap == row.Swap && old.Reserve == row.Reserve && old.WorkloadSwap == row.WorkloadSwap {
			return state.Refuse("the recorded hardware is the same")
		}
		if r.At < old.At {
			return state.Refuse("the hardware report is older than the recorded one")
		}
		i := slices.IndexFunc(b.Nodes, func(n NodeHardware) bool { return n.Node == r.Node })
		b.Nodes[i] = row
	} else {
		if len(b.Nodes) >= maxNodeHardware {
			return nil, state.Invalid
		}
		b.Nodes = append(b.Nodes, row)
		slices.SortFunc(b.Nodes, func(a, c NodeHardware) int { return strings.Compare(a.Node, c.Node) })
	}
	b.Revision++
	raw, err := json.Marshal(b)
	if err != nil {
		return nil, state.Invalid
	}
	return writeCheckpoint(s, NodeHardwareKey, p.Cluster, p.TrustRoot, b.Revision, raw)
}

var nodeHardwareBook = Book{
	Key: NodeHardwareKey,
	Reduce: byKind(map[state.CommandKind]reducer{state.ModuleReport: func(p Policy, s state.State, cmd state.Command) (map[string][]byte, state.Code) {
		return p.reduceNodeHardware(s, cmd)
	}}),
	AdmitReport: func(p Policy, s state.State, cmd state.Command) error {
		_, err := p.nodeHardwareReport(s, cmd)
		return err
	},
	ReportOnly: true,
}
