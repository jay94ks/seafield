// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"math"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/identity"
)

// NodeSealsKey holds the seal public key each node published for its current
// identity key (per-node sealing, devel next-version/per-node-sealing.md). It
// is public data in an object of its own, so a node publishing its key never
// takes part in the members object's root-revision CAS that joins, removals and
// every other membership change are judged on.
const NodeSealsKey = "control/node-seals"

// maxNodeSeals bounds the object; a cluster has far fewer nodes.
const maxNodeSeals = 1024

type nodeSeals struct {
	Schema uint8
	// Seals maps an identity key (hex) to the seal public key (hex) it
	// published. Only a current member's entry counts and a write drops the
	// others, so a removed node's entry never outlives the next publish.
	Seals map[string]string
}

// NodeSealReport is a node's own signed report of its seal public key. It is
// public: no secret is in it.
type NodeSealReport struct {
	Schema              uint8
	Cluster, Reporter   [32]byte
	RootRevision, Epoch uint64
	At                  uint64
	Seal                [32]byte
	Signature           []byte
}

func NodeSealBytes(r NodeSealReport) []byte {
	r.Signature = nil
	raw, _ := json.Marshal(r)
	return append([]byte("sfc-node-seal-report-1\x00"), raw...)
}

func (r NodeSealReport) Command() (state.Command, error) {
	raw, err := json.Marshal(r)
	if err != nil {
		return state.Command{}, err
	}
	cmd := state.Command{Kind: state.ModuleReport, Actor: "node/" + hex.EncodeToString(r.Reporter[:]), Epoch: r.Epoch, Key: NodeSealsKey, Expected: r.RootRevision, Value: string(raw)}
	cmd.RequestID = state.ReportRequestID(cmd)
	_, err = state.EncodeCommand(cmd)
	return cmd, err
}

func (p Policy) nodeSeals(s state.State) (nodeSeals, error) {
	var out nodeSeals
	o := s.Object(NodeSealsKey)
	if !o.Present {
		return nodeSeals{Schema: 1, Seals: map[string]string{}}, nil
	}
	if canonical([]byte(o.Value), &out) != nil || out.Schema != 1 || len(out.Seals) > maxNodeSeals {
		return out, ErrCatalog
	}
	return out, nil
}

// NodeSealKey is the seal public key node published for its current identity
// key, or false while it has not, or when it is no member (removed, or never
// joined). Judged on the committed state alone.
func (p Policy) NodeSealKey(s state.State, node [32]byte) ([32]byte, bool) {
	members, err := p.Members(s)
	if err != nil || !members.MemberKey(node) {
		return [32]byte{}, false
	}
	seals, err := p.nodeSeals(s)
	if err != nil {
		return [32]byte{}, false
	}
	raw, ok := seals.Seals[hex.EncodeToString(node[:])]
	if !ok {
		return [32]byte{}, false
	}
	key, err := identity.ParseKey(raw)
	if err != nil || key == ([32]byte{}) {
		return [32]byte{}, false
	}
	return key, true
}

func (p Policy) nodeSealReport(s state.State, cmd state.Command) (NodeSealReport, error) {
	var r NodeSealReport
	if cmd.Key != NodeSealsKey || cmd.Kind != state.ModuleReport || canonical([]byte(cmd.Value), &r) != nil || r.Schema != 1 || r.Cluster != p.Cluster || r.Epoch != s.ModuleEpoch() || r.RootRevision != s.Object(NodeSealsKey).Revision || r.At == 0 || r.At > math.MaxInt64 || r.Seal == ([32]byte{}) || !ed25519.Verify(r.Reporter[:], NodeSealBytes(r), r.Signature) {
		return r, ErrCatalog
	}
	want, err := r.Command()
	current, pe := p.Current(s)
	if err != nil || want != cmd || pe != nil {
		return r, ErrCatalog
	}
	// Only a full member publishes a seal key, and only for its own identity.
	members, err := current.Members(s)
	if err != nil || !members.MemberKey(r.Reporter) {
		return r, ErrCatalog
	}
	return r, nil
}

// ResolveNodeSealReport turns a node's signed seal report into its command.
func (p Policy) ResolveNodeSealReport(s state.State, caller [32]byte, raw []byte) (state.Command, error) {
	var r NodeSealReport
	if canonical(raw, &r) != nil || r.Reporter != caller {
		return state.Command{}, ErrCatalog
	}
	cmd, err := r.Command()
	if err == nil {
		_, err = p.nodeSealReport(s, cmd)
	}
	return cmd, err
}

func (p Policy) reduceNodeSeals(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	r, err := p.nodeSealReport(s, cmd)
	if err != nil {
		return nil, state.Forbidden
	}
	current, err := p.Current(s)
	if err != nil {
		return nil, state.Invalid
	}
	members, err := current.Members(s)
	if err != nil {
		return nil, state.Invalid
	}
	seals, err := p.nodeSeals(s)
	if err != nil {
		return nil, state.Invalid
	}
	self, seal := hex.EncodeToString(r.Reporter[:]), hex.EncodeToString(r.Seal[:])
	if seals.Seals[self] == seal {
		return nil, state.NotMet
	}
	out := nodeSeals{Schema: 1, Seals: map[string]string{}}
	for node, key := range seals.Seals {
		if k, err := identity.ParseKey(node); err == nil && members.MemberKey(k) {
			out.Seals[node] = key
		}
	}
	out.Seals[self] = seal
	if len(out.Seals) > maxNodeSeals {
		return nil, state.Invalid
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, state.Invalid
	}
	return map[string][]byte{NodeSealsKey: raw}, state.Applied
}

// nodeSealsBook is the NodeSealsKey book (books.go).
var nodeSealsBook = Book{
	Key: NodeSealsKey,
	AdmitReport: func(p Policy, s state.State, cmd state.Command) error {
		_, err := p.nodeSealReport(s, cmd)
		return err
	},
	ReportOnly: true,
	Reduce:     Policy.reduceNodeSeals,
}
