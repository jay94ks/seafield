// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"maps"
	"math"
	"sort"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/identity"
)

// IngressAppliedKey records, per node, the ingress tree revision that node's
// ingress serves (devel/design/ingress-mappable-slots-handoff.md 2.A.5).
// Retirement waits on it: after the commit that removes an app's Auto slots
// at tree revision R, a Task is taken down once every live ingress node
// reports Revision >= R. It is a book of its own so that node reports never
// touch the tree checkpoint.
const IngressAppliedKey = "control/ingress-applied"

// IngressAppliedReport is one node's report: the tree revision it now serves.
type IngressAppliedReport struct {
	Schema  uint8
	Cluster [32]byte
	// Node is the member name; Key its current peer key, which signs.
	Node      string
	Key       [32]byte
	Tree      uint64
	Epoch, At uint64
	Signature []byte
}

// IngressApplied is one node's last reported revision.
type IngressApplied struct {
	Tree uint64
	At   uint64
}

type ingressAppliedCheckpoint struct {
	Schema   uint8
	Cluster  [32]byte
	Revision uint64
	Nodes    map[string]IngressApplied
}

func IngressAppliedReportBytes(r IngressAppliedReport) []byte {
	r.Signature = nil
	raw, _ := json.Marshal(r)
	return append([]byte("sfc-ingress-applied-report-1\x00"), raw...)
}

// Command is the node report command. Each node writes only its own row
// and the row only moves forward, so the root revision is not a CAS here
// (state.ingressAppliedReport): many nodes report the same tree revision at
// once and none should have to retry for another's row.
func (r IngressAppliedReport) Command() (state.Command, error) {
	raw, err := json.Marshal(r)
	if err != nil {
		return state.Command{}, err
	}
	cmd := state.Command{Kind: state.ModuleReport, Actor: "node/" + hex.EncodeToString(r.Key[:]), Epoch: r.Epoch, Key: IngressAppliedKey, Value: string(raw)}
	cmd.RequestID = state.ReportRequestID(cmd)
	_, err = state.EncodeCommand(cmd)
	return cmd, err
}

// IngressAppliedNodes is every node's last report, by member name.
func (p Policy) IngressAppliedNodes(s state.State) (map[string]IngressApplied, error) {
	disk, err := p.ingressApplied(s)
	return disk.Nodes, err
}

func (p Policy) ingressApplied(s state.State) (ingressAppliedCheckpoint, error) {
	raw, revision, err := readCheckpoint(s, IngressAppliedKey, p.Cluster, p.TrustRoot)
	if err != nil {
		return ingressAppliedCheckpoint{}, err
	}
	if raw == nil {
		return ingressAppliedCheckpoint{Schema: 1, Cluster: p.Cluster, Nodes: map[string]IngressApplied{}}, nil
	}
	var disk ingressAppliedCheckpoint
	if canonical(raw, &disk) != nil || disk.Schema != 1 || disk.Cluster != p.Cluster || disk.Revision != revision {
		return ingressAppliedCheckpoint{}, ErrCatalog
	}
	if disk.Nodes == nil {
		disk.Nodes = map[string]IngressApplied{}
	}
	for node, row := range disk.Nodes {
		if !validID(node) || row.Tree == 0 || row.At == 0 {
			return ingressAppliedCheckpoint{}, ErrCatalog
		}
	}
	return disk, nil
}

// IngressAppliedPending lists the nodes of nodes whose last report is below
// revision, sorted. The caller passes the live ingress nodes (liveness is
// not in Raft: a node lost for 30 seconds is not waited for).
func (p Policy) IngressAppliedPending(s state.State, revision uint64, nodes []string) ([]string, error) {
	rows, err := p.IngressAppliedNodes(s)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, n := range nodes {
		if rows[n].Tree < revision {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out, nil
}

func (p Policy) ingressAppliedReport(s state.State, cmd state.Command) (IngressAppliedReport, error) {
	var r IngressAppliedReport
	if cmd.Kind != state.ModuleReport || cmd.Key != IngressAppliedKey || canonical([]byte(cmd.Value), &r) != nil || r.Schema != 1 || r.Cluster != p.Cluster || r.Epoch != s.ModuleEpoch() || !validID(r.Node) || r.Tree == 0 || r.At == 0 || r.At > math.MaxInt64 || !ed25519.Verify(r.Key[:], IngressAppliedReportBytes(r), r.Signature) {
		return r, ErrCatalog
	}
	want, err := r.Command()
	if err != nil || cmd != want {
		return r, ErrCatalog
	}
	d, err := p.Members(s)
	if err != nil {
		return r, err
	}
	entry, ok := d.Entry(r.Node)
	key, err := identity.ParseKey(entry.CurrentPeer().Key)
	if !ok || err != nil || key != r.Key || !d.MemberKey(r.Key) {
		return r, access.ErrDenied
	}
	// A node cannot have served a revision the tree has not reached.
	book, err := p.IngressTree(s)
	if err != nil || r.Tree > book.Revision {
		return r, ErrCatalog
	}
	return r, nil
}

// ResolveIngressAppliedReport admits a report raw sent by the node caller.
func (p Policy) ResolveIngressAppliedReport(s state.State, caller [32]byte, raw []byte) (state.Command, error) {
	var r IngressAppliedReport
	if canonical(raw, &r) != nil || r.Key != caller {
		return state.Command{}, access.ErrDenied
	}
	cmd, err := r.Command()
	if err != nil {
		return cmd, err
	}
	_, err = p.ingressAppliedReport(s, cmd)
	return cmd, err
}

func (p Policy) reduceIngressApplied(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	r, err := p.ingressAppliedReport(s, cmd)
	if err != nil {
		return nil, state.Forbidden
	}
	disk, err := p.ingressApplied(s)
	if err != nil {
		return nil, state.Invalid
	}
	// Forward only; an equal or older revision changes nothing.
	if old := disk.Nodes[r.Node]; old.Tree >= r.Tree {
		return nil, state.ConditionFailed
	}
	nodes := maps.Clone(disk.Nodes)
	// Rows of nodes that left the membership go with the next write.
	if d, err := p.Members(s); err == nil {
		for n := range nodes {
			if _, ok := d.Entry(n); !ok {
				delete(nodes, n)
			}
		}
	}
	nodes[r.Node] = IngressApplied{Tree: r.Tree, At: r.At}
	next := ingressAppliedCheckpoint{Schema: 1, Cluster: p.Cluster, Revision: disk.Revision + 1, Nodes: nodes}
	raw, err := json.Marshal(next)
	if err != nil || len(raw) > 1<<20 {
		return nil, state.ConditionFailed
	}
	return writeCheckpoint(s, IngressAppliedKey, p.Cluster, p.TrustRoot, next.Revision, raw)
}

// ingressAppliedBook is the IngressAppliedKey Raft book (see book.go). It
// takes node reports only.
var ingressAppliedBook = Book{
	Key:    IngressAppliedKey,
	Reduce: Policy.reduceIngressApplied,
	AdmitReport: func(p Policy, s state.State, cmd state.Command) error {
		_, err := p.ingressAppliedReport(s, cmd)
		return err
	},
}
