// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/web/store"
)

// Ingress tree (devel/design/ingress-mappable-slots.md, handoff 2.D): the
// mappable/slot records of one scope, read flat with each one's parent, and
// changes as tree ops. A tenant page is the tenant's scope; /cluster/ingress
// is the cluster scope "-" (system administrator). Records are sfcd's
// (camelCase); op values are the tree package's values and may be written
// in camelCase too.

// ingressStaticBodyMax: a static body that fits one signed change (the
// 64 KiB change document, base64), until the split upload exists.
const ingressStaticBodyMax = 46 << 10

func ingressScope(r *http.Request) string {
	if t := r.PathValue("t"); t != "" {
		return t
	}
	return control.IngressClusterScope
}

// ingressMappable is one node of the built tree: an explicit point (Point
// set) or one the split made.
type ingressMappable struct {
	ID       string       `json:"id"`
	Kind     string       `json:"kind"`
	Address  tree.Address `json:"address"`
	At       string       `json:"at"`
	Parent   string       `json:"parent,omitempty"`
	Implicit bool         `json:"implicit,omitempty"`
	Point    *tree.Point  `json:"point,omitempty"`
	// Patterns are the pattern slots in match order; Wildcard the fallback.
	Patterns []string `json:"patterns,omitempty"`
	Wildcard string   `json:"wildcard,omitempty"`
}

type ingressSlotRow struct {
	tree.Slot
	At     string `json:"at"`
	Parent string `json:"parent,omitempty"`
}

type ingressTreePage struct {
	Revision  uint64            `json:"revision"`
	Root      uint64            `json:"root"`
	Mappables []ingressMappable `json:"mappables"`
	Slots     []ingressSlotRow  `json:"slots"`
	// Domains: top-level host → mappable ID; Orphans: slots no domain
	// covers (not served).
	Domains map[string]string `json:"domains"`
	Orphans []string          `json:"orphans"`
	AsOf    string            `json:"asOf"`
}

func (s *Server) ingressTreePage(v control.IngressTreeView, scope string) ingressTreePage {
	b := tree.Build(v.Tree)
	out := ingressTreePage{Revision: v.Revision, Root: v.Roots[scope], Mappables: []ingressMappable{}, Slots: []ingressSlotRow{},
		Domains: b.Domains, Orphans: b.Orphans, AsOf: rfc3339(s.now())}
	if out.Orphans == nil {
		out.Orphans = []string{}
	}
	for _, id := range sortedIDs(b.Nodes) {
		n := b.Nodes[id]
		out.Mappables = append(out.Mappables, ingressMappable{ID: n.ID, Kind: n.Kind, Address: n.Address, At: n.Address.String(), Parent: n.Parent, Implicit: n.Implicit, Point: n.Point, Patterns: n.Patterns, Wildcard: n.Wildcard})
	}
	for _, id := range sortedIDs(v.Tree.Slots) {
		sl := v.Tree.Slots[id]
		out.Slots = append(out.Slots, ingressSlotRow{Slot: sl, At: sl.Address.String(), Parent: b.SlotParent[id]})
	}
	return out
}

func sortedIDs[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// GET /t/{t}/ingress/tree, GET /cluster/ingress/tree → {revision, root,
// mappables:[{id, kind, address, at, parent?, implicit?, point?, patterns?,
// wildcard?}], slots:[{…slot record, at, parent?}] (at: the address as text), domains, orphans,
// asOf}. root is the scope's root revision, the expected of a change.
func (s *Server) handleIngressTree(w http.ResponseWriter, r *http.Request, ws *webSession) {
	scope := ingressScope(r)
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (ingressTreePage, error) {
		v, err := c.IngressTree(ctx, scope)
		if err != nil {
			return ingressTreePage{}, err
		}
		return s.ingressTreePage(v.View, scope), nil
	})
}

type ingressChangeReq struct {
	OpID     string    `json:"opId,omitempty"`
	Ops      []tree.Op `json:"ops"`
	Expected uint64    `json:"expected,omitempty"`
}

// ingressChange builds the change of one request: the scope, the slot for
// slot control, the ops checked for size. Expected 0 takes the current
// scope root (or slot revision).
func ingressChange(ctx context.Context, c sfc.Conn, scope, slot string, req ingressChangeReq) (string, control.IngressTreeChange, uint64, error) {
	if len(req.Ops) == 0 || len(req.Ops) > 256 {
		return "", control.IngressTreeChange{}, 0, invalid("ops: 1 to 256 ops")
	}
	for _, op := range req.Ops {
		if op.Op != tree.OpSlotAdd && op.Op != tree.OpSlotUpdate {
			continue
		}
		var v tree.SlotValue
		if json.Unmarshal(op.Value, &v) == nil && v.Static != nil && len(v.Static.Body) > ingressStaticBodyMax {
			return "", control.IngressTreeChange{}, 0, invalid("a static body is at most 46 KiB for now")
		}
	}
	read, err := c.IngressTree(ctx, scope)
	if err != nil {
		return "", control.IngressTreeChange{}, 0, err
	}
	ch := control.IngressTreeChange{Scope: scope, Slot: slot, Ops: req.Ops}
	if err := resolveRoutables(ctx, c, &ch); err != nil {
		return "", control.IngressTreeChange{}, 0, err
	}
	if slot == "" {
		return sfc.ActionIngressTreeChange, ch, expectedOr(req.Expected, read.View.Roots[scope]), nil
	}
	sl, ok := read.View.Tree.Slots[slot]
	if !ok {
		return "", control.IngressTreeChange{}, 0, &httpErr{http.StatusNotFound, "not-found", "no such slot"}
	}
	return sfc.ActionIngressSlotControl, ch, expectedOr(req.Expected, sl.Revision), nil
}

// resolveRoutables fills the tag a routable-set op resolves to (X10):
// an untagged kind takes the latest tag every node of the cluster has
// (ServerVersion.ClusterFeatures), so the change is signed with it.
func resolveRoutables(ctx context.Context, c sfc.Conn, ch *control.IngressTreeChange) error {
	if !slices.ContainsFunc(ch.Ops, func(op tree.Op) bool { return op.Op == tree.OpRoutableSet }) {
		return nil
	}
	v, err := c.ServerVersion(ctx)
	if err != nil {
		return err
	}
	var list []buildinfo.Feature
	for _, n := range v.ClusterFeatures {
		if f, ok := buildinfo.ParseFeature(n); ok {
			list = append(list, f)
		}
	}
	features, _ := buildinfo.NewFeatures(list...)
	if err := control.ResolveIngressRoutables(ch, features); err != nil {
		return &httpErr{http.StatusUnprocessableEntity, string(tree.CodeRoutableUnknown), err.Error()}
	}
	return nil
}

// ingressRefused is a tree refusal as an HTTP error: 409 for a stale
// expected, 422 otherwise; the code is the INGRESS_* code.
func ingressRefused(p sfc.IngressTreePlan) error {
	status := http.StatusUnprocessableEntity
	if p.Code == string(tree.CodeStale) {
		status = http.StatusConflict
	}
	msg := p.Why
	if p.At != "" {
		msg = p.At + ": " + p.Why
	}
	return &httpErr{status, p.Code, msg}
}

type ingressPlanView struct {
	Revision uint64   `json:"revision,omitempty"`
	Changed  []string `json:"changed"`
	Warnings []string `json:"warnings"`
	Code     string   `json:"code,omitempty"`
	At       string   `json:"at,omitempty"`
	Why      string   `json:"why,omitempty"`
}

// POST /t/{t}/ingress/tree/plan, /cluster/ingress/tree/plan {ops,
// expected?, slot?} → {revision, changed, warnings} or {code, at, why}: the
// change applied without committing it (slot: a slot control change).
func (s *Server) handleIngressTreePlan(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		ingressChangeReq
		Slot string `json:"slot,omitempty"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	scope := ingressScope(r)
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (ingressPlanView, error) {
		action, ch, expected, err := ingressChange(ctx, c, scope, req.Slot, req.ingressChangeReq)
		if err != nil {
			return ingressPlanView{}, err
		}
		p, err := c.PlanIngressTree(ctx, action, ch, expected)
		if err != nil {
			return ingressPlanView{}, err
		}
		out := ingressPlanView{Revision: p.Revision, Changed: p.Changed, Warnings: p.Warnings, Code: p.Code, At: p.At, Why: p.Why}
		if out.Changed == nil {
			out.Changed = []string{}
		}
		if out.Warnings == nil {
			out.Warnings = []string{}
		}
		return out, nil
	})
}

// POST /t/{t}/ingress/tree/changes, /cluster/ingress/tree/changes {opId,
// ops, expected?} → ingress-tree-change (expected: the scope root).
// POST …/ingress/slots/{id}/control {opId, ops, expected?} →
// ingress-slot-control: enable, switch and disabled-set on that slot
// (expected: the slot revision). The change is planned first, so a refusal
// is an error with its INGRESS_* code (409 for a stale expected) and
// nothing is signed.
func (s *Server) handleIngressTreeChange(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req ingressChangeReq
	if !readJSON(w, r, &req) {
		return
	}
	scope, slot := ingressScope(r), r.PathValue("id")
	var removed []string
	for _, op := range req.Ops {
		if op.Op == tree.OpDomainRemove || op.Op == tree.OpDomainReject {
			removed = append(removed, op.Address)
		}
	}
	var after func(o *store.Op) map[string]any
	if len(removed) > 0 {
		after = func(o *store.Op) map[string]any {
			if o.State == store.OpApplied {
				s.ingressDomainsRemoved(context.WithoutCancel(r.Context()), ws, removed)
			}
			return nil
		}
	}
	s.sharedCreateWith(w, r, ws, req.OpID, req, func(ctx context.Context, c sfc.Conn, _ sfc.Session) (string, any, uint64, string, error) {
		action, ch, expected, err := ingressChange(ctx, c, scope, slot, req)
		if err != nil {
			return "", nil, 0, "", err
		}
		p, err := c.PlanIngressTree(ctx, action, ch, expected)
		if err != nil {
			return "", nil, 0, "", err
		}
		if p.Code != "" {
			return "", nil, 0, "", ingressRefused(p)
		}
		target := "ingress/" + scope
		if slot != "" {
			target = "ingress/" + scope + "/" + slot
		}
		return action, ch, expected, target, nil
	}, nil, after)
}

// ingressDomainsRemoved runs after a change this web applied took domains
// out of the ingress tree (domain-remove, or domain-reject of a request),
// with ws, the person who made it. The web's DNS domain rows and their
// provider use marks are cleaned up here (the external integrations
// thread's part; a change made with sfcli is found by that cleanup's own
// read).
func (s *Server) ingressDomainsRemoved(ctx context.Context, ws *webSession, domains []string) {
	s.log.Info("ingress domains removed", "user", ws.user.Username, "domains", domains)
	s.dnsDomainsGone(ctx, ws, domains)
}
