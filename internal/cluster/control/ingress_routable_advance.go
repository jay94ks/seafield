// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// Moving untagged Routables to a newer latest (X22, devel/design/
// ingress-tree/routable.md "Routable Kind와 X10"): when the cluster's
// feature intersection gains a newer tag of a family, the leader reports
// the records that can follow it (IngressRoutablePlan); the FSM checks each
// one again and moves Resolved. A record whose Config cannot follow (its
// Compile with the new kind fails) stays on its tag; readers see that as
// held (IngressRoutablePlan.Held), computed from the tree and the
// intersection, so nothing about it is stored.
//
// The entry carries the feature of every new tag (always past the 0.1.0
// baseline, because the baseline tags are the lowest), so a build that
// does not know the report also lacks the feature and halts instead of
// diverging (upgrades.md 3-2).

// maxRoutableAdvances bounds one report.
const maxRoutableAdvances = 64

// IngressRoutableAdvanceReport moves the listed records. Expected is the
// book's root revision (the module CAS).
type IngressRoutableAdvanceReport struct {
	Schema              uint8
	Type                string // IngressRoutableAdvanceAction
	Cluster, Owner      [32]byte
	Advances            []IngressRoutableAdvance
	Expected, Epoch, At uint64
	Signature           []byte
}

// IngressRoutableHeld is an untagged record that stays on its tag although
// a newer latest exists: its Config cannot follow (‘latest로 못 옮김’).
type IngressRoutableHeld struct {
	Point, Address string
	From, To       string
	Reason         string
}

// IngressRoutablePlan is what the leader would send now, and what stays.
type IngressRoutablePlan struct {
	Advances []IngressRoutableAdvance
	Held     []IngressRoutableHeld
}

func IngressRoutableAdvanceReportBytes(r IngressRoutableAdvanceReport) []byte {
	r.Signature = nil
	raw, _ := json.Marshal(r)
	return append([]byte("sfc-ingress-routable-advance-1\x00"), raw...)
}

// Features is the X10 features the report's entry carries: the feature of
// every tag it moves to.
func (r IngressRoutableAdvanceReport) Features() (buildinfo.Features, error) {
	var list []buildinfo.Feature
	for _, a := range r.Advances {
		to, ok := tree.ParseKind(a.To)
		if !ok {
			return buildinfo.Features{}, fmt.Errorf("%w: advance to %q", ErrRoutableFeature, a.To)
		}
		f, uses, err := RoutableFeature(to)
		if err != nil {
			return buildinfo.Features{}, err
		}
		if !uses {
			return buildinfo.Features{}, fmt.Errorf("%w: advance to baseline %s", ErrRoutableFeature, to)
		}
		list = append(list, f)
	}
	out, ok := buildinfo.NewFeatures(dedupe(list)...)
	if !ok {
		return buildinfo.Features{}, fmt.Errorf("%w: too many kinds in one advance", ErrRoutableFeature)
	}
	return out, nil
}

// Command is the report's entry, with its features (outside the signature,
// inside the entry digest).
func (r IngressRoutableAdvanceReport) Command() (state.Command, error) {
	features, err := r.Features()
	if err != nil {
		return state.Command{}, err
	}
	raw, err := json.Marshal(r)
	if err != nil {
		return state.Command{}, err
	}
	cmd := state.Command{Kind: state.ModuleReport, Actor: "node/" + hex.EncodeToString(r.Owner[:]), Epoch: r.Epoch, Key: IngressTreeKey, Expected: r.Expected, Value: string(raw), Features: features}
	cmd.RequestID = state.ReportRequestID(cmd)
	_, err = state.EncodeCommand(cmd)
	return cmd, err
}

// isIngressRoutableAdvance tells an advance report from an Auto sync report
// on the same book.
func isIngressRoutableAdvance(cmd state.Command) bool {
	var probe struct{ Type string }
	return cmd.Kind == state.ModuleReport && json.Unmarshal([]byte(cmd.Value), &probe) == nil && probe.Type == IngressRoutableAdvanceAction
}

// ingressAdvanceReport checks a report command: shape, signature, entry
// features, member.
func (p Policy) ingressAdvanceReport(s state.State, cmd state.Command) (IngressRoutableAdvanceReport, error) {
	var r IngressRoutableAdvanceReport
	if cmd.Kind != state.ModuleReport || cmd.Key != IngressTreeKey || canonical([]byte(cmd.Value), &r) != nil || r.Schema != 1 || r.Type != IngressRoutableAdvanceAction || r.Cluster != p.Cluster || r.Epoch != s.ModuleEpoch() || r.At == 0 || r.At > math.MaxInt64 || len(r.Advances) == 0 || len(r.Advances) > maxRoutableAdvances || !ed25519.Verify(r.Owner[:], IngressRoutableAdvanceReportBytes(r), r.Signature) {
		return r, ErrCatalog
	}
	want, err := r.Command()
	if err != nil || cmd != want {
		return r, ErrCatalog
	}
	d, err := p.Members(s)
	if err != nil || !d.MemberKey(r.Owner) {
		return r, access.ErrDenied
	}
	return r, nil
}

// ResolveIngressRoutableAdvanceReport is the leader's admission of the
// report it sends itself.
func (p Policy) ResolveIngressRoutableAdvanceReport(s state.State, caller [32]byte, raw []byte) (state.Command, error) {
	var r IngressRoutableAdvanceReport
	if canonical(raw, &r) != nil || r.Owner != caller {
		return state.Command{}, access.ErrDenied
	}
	cmd, err := r.Command()
	if err != nil {
		return cmd, err
	}
	_, err = p.ingressAdvanceReport(s, cmd)
	return cmd, err
}

// PlanIngressRoutables is what moving to the latest under cluster (the
// feature intersection every member announces) would do to the committed
// tree now.
func (p Policy) PlanIngressRoutables(s state.State, cluster buildinfo.Features) (IngressRoutablePlan, error) {
	book, err := p.IngressTree(s)
	if err != nil {
		return IngressRoutablePlan{}, err
	}
	return planRoutableAdvances(book.Tree, cluster), nil
}

// planRoutableAdvances splits the records with a newer latest into those
// whose Config follows it and those held on their tag.
func planRoutableAdvances(t tree.Tree, cluster buildinfo.Features) IngressRoutablePlan {
	var out IngressRoutablePlan
	t = tree.Tree{Points: maps.Clone(t.Points), Slots: t.Slots, Maintenance: t.Maintenance}
	for _, a := range IngressRoutableAdvances(t, cluster) {
		if err := advanceOne(t, a); err != nil {
			out.Held = append(out.Held, IngressRoutableHeld{Point: a.Point, Address: t.Points[a.Point].Address.String(), From: a.From, To: a.To, Reason: err.Error()})
			continue
		}
		out.Advances = append(out.Advances, a)
		if len(out.Advances) == maxRoutableAdvances {
			break
		}
	}
	return out
}

var errAdvance = errors.New("cannot move to latest")

// advanceOne checks advance a against tree t and moves the record in t
// (t's Points must be a map the caller may change).
func advanceOne(t tree.Tree, a IngressRoutableAdvance) error {
	pt, ok := t.Points[a.Point]
	if !ok || pt.Routable == nil {
		return fmt.Errorf("%w: no code-driven record %s", errAdvance, a.Point)
	}
	k, kok := tree.ParseKind(pt.Routable.Kind)
	from, fok := tree.ParseKind(a.From)
	to, tok := tree.ParseKind(a.To)
	if !kok || !fok || !tok || k.Exact() || pt.Routable.Resolved != a.From || !to.Exact() || to.Family() != k.Family() || to.Tag <= from.Tag {
		return fmt.Errorf("%w: %s is %s/%s, not %s → %s", errAdvance, pt.Address, pt.Routable.Kind, pt.Routable.Resolved, a.From, a.To)
	}
	moved := pt
	ref := *pt.Routable
	ref.Resolved = a.To
	moved.Routable = &ref
	next := tree.Tree{Points: maps.Clone(t.Points), Slots: t.Slots, Maintenance: t.Maintenance}
	next.Points[a.Point] = moved
	if err := compileRoutable(next, a.Point); err != nil {
		return fmt.Errorf("%w: %s", errAdvance, err)
	}
	t.Points[a.Point] = moved
	return nil
}

// compileRoutable runs the Compile of the record at point id in t, as
// every ingress node will (not exact: the record follows latest).
func compileRoutable(t tree.Tree, id string) error {
	v := tree.Build(t)
	for nid, n := range v.Nodes {
		if n.Point != nil && n.Point.ID == id {
			_, _, err := v.CompileNode(nid)
			return err
		}
	}
	return fmt.Errorf("record %s is not in the built tree", id)
}

func (p Policy) reduceIngressRoutableAdvance(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	p, err := p.Current(s)
	if err != nil {
		return nil, state.Invalid
	}
	r, err := p.ingressAdvanceReport(s, cmd)
	if err != nil {
		return nil, state.Forbidden
	}
	book, err := p.IngressTree(s)
	if err != nil {
		return nil, state.Invalid
	}
	t := tree.Tree{Points: maps.Clone(book.Tree.Points), Slots: book.Tree.Slots, Maintenance: book.Tree.Maintenance}
	seen := map[string]bool{}
	for _, a := range r.Advances {
		if seen[a.Point] || advanceOne(t, a) != nil {
			return nil, state.ConditionFailed
		}
		seen[a.Point] = true
	}
	if tree.Validate(t) != nil || checkStoredRoutables(t) != nil {
		return nil, state.ConditionFailed
	}
	next := book.Revision + 1
	out := IngressTreeState{Revision: next, Roots: maps.Clone(book.Roots), Tree: t, AutoStatus: book.AutoStatus}
	changed := slices.Sorted(maps.Keys(seen))
	for _, id := range changed {
		out.Roots[ingressScopeOf(t.Points[id].Owner)] = next
	}
	out.Last = &IngressTreeLast{Advance: slices.Clone(r.Advances), From: book.Revision, To: next, Changed: changed}
	return p.writeIngressTree(s, out)
}

// ingressAdvanceSummary is an advance in one line for events.
func ingressAdvanceSummary(t tree.Tree, list []IngressRoutableAdvance) string {
	parts := make([]string, 0, len(list))
	for _, a := range list {
		at := a.Point
		if pt, ok := t.Points[a.Point]; ok {
			at = pt.Address.String()
		}
		parts = append(parts, at+" "+a.From+" → "+a.To)
	}
	return "routable advance " + strings.Join(parts, "; ")
}
