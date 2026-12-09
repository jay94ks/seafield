// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"net/http"
	"sort"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/web/sfc"
)

// Per-node ingress slot holds (ingress tree P1, sfcd ingress-slot-hold):
// stop one slot (or one entry of it) on one node for a while, without
// Raft. sfcd relays the call to that node; a cluster manager may hold any
// slot, a tenant's route manager its own. Each node answers with the holds
// and slot states the session may see.

type ingressHoldView struct {
	Node  string `json:"node"`
	Slot  string `json:"slot"`
	Entry string `json:"entry,omitempty"`
	By    string `json:"by"`
	// At (set) and Until (ends), Unix seconds.
	At     int64  `json:"at"`
	Until  int64  `json:"until"`
	Reason string `json:"reason,omitempty"`
}

// ingressSlotStateView: a slot that takes no traffic on node now, with why
// (state off, held or no-target; cause is the mappable above voted off).
type ingressSlotStateView struct {
	Node   string `json:"node"`
	Slot   string `json:"slot"`
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
	Cause  string `json:"cause,omitempty"`
}

// ingressHoldNode is one node's answer: tree (the tree revision it
// serves), or error when it could not be read (unreachable).
type ingressHoldNode struct {
	Node  string `json:"node"`
	Tree  uint64 `json:"tree,omitempty"`
	Error string `json:"error,omitempty"`
}

type ingressHoldsView struct {
	Items  []ingressHoldView      `json:"items"`
	States []ingressSlotStateView `json:"states"`
	Nodes  []ingressHoldNode      `json:"nodes"`
}

func (v *ingressHoldsView) add(r control.IngressSlotHoldResult) {
	v.Nodes = append(v.Nodes, ingressHoldNode{Node: r.Node, Tree: r.Tree})
	for _, h := range r.Holds {
		v.Items = append(v.Items, ingressHoldOf(r.Node, h))
	}
	for _, st := range r.States {
		v.States = append(v.States, ingressSlotStateView{r.Node, st.Slot, st.State, st.Reason, st.Cause})
	}
}

func ingressHoldOf(node string, h ingress.SlotHold) ingressHoldView {
	return ingressHoldView{Node: node, Slot: h.Slot, Entry: h.Entry, By: h.By, At: int64(h.At), Until: int64(h.Until), Reason: h.Reason}
}

func (v *ingressHoldsView) sort() {
	sort.SliceStable(v.Items, func(i, j int) bool {
		a, b := v.Items[i], v.Items[j]
		if a.Node != b.Node {
			return a.Node < b.Node
		}
		if a.Slot != b.Slot {
			return a.Slot < b.Slot
		}
		return a.Entry < b.Entry
	})
}

// GET /ingress/holds?node= → {items:[{node, slot, entry?, by, at, until,
// reason?}], states:[{node, slot, state, reason?, cause?}], nodes:[{node,
// tree?, error?}]}. With node, that node's; without, every active node's
// (a node that cannot be read is in nodes with error, the rest still
// answer). Only the holds of slots the session may control are listed.
func (s *Server) handleIngressHolds(w http.ResponseWriter, r *http.Request, ws *webSession) {
	node := r.URL.Query().Get("node")
	if node != "" && !(control.IngressSlotHold{Node: node, Action: "list"}).Valid() {
		writeError(w, http.StatusUnprocessableEntity, "invalid", "node is not a node name")
		return
	}
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (ingressHoldsView, error) {
		v := ingressHoldsView{Items: []ingressHoldView{}, States: []ingressSlotStateView{}, Nodes: []ingressHoldNode{}}
		if node != "" {
			res, err := c.IngressSlotHold(ctx, control.IngressSlotHold{Node: node, Action: "list"})
			if err != nil {
				return v, err
			}
			v.add(res)
			return v, nil
		}
		var nodes []string
		if err := eachMember(ctx, c, func(m memberView, _ sfc.MembersPage) bool {
			if m.Phase == sfc.NodePhaseActive {
				nodes = append(nodes, m.ID)
			}
			return true
		}); err != nil {
			return v, err
		}
		sort.Strings(nodes)
		for _, n := range nodes {
			res, err := c.IngressSlotHold(ctx, control.IngressSlotHold{Node: n, Action: "list"})
			var me *sfc.Error
			switch {
			case err == nil:
				v.add(res)
			case errors.As(err, &me) && me.Code == sfc.CodeTransport, errors.As(err, &me) && me.Code == sfc.CodeUnknown:
				v.Nodes = append(v.Nodes, ingressHoldNode{Node: n, Error: "unreachable"})
			default:
				return v, err
			}
		}
		v.sort()
		return v, nil
	})
}

// ingressHoldRefusal is sfcd's result Code as an HTTP answer.
func ingressHoldRefusal(code string) error {
	switch code {
	case "INGRESS_NOT_OWNER":
		return &httpErr{http.StatusForbidden, code, "the session may not hold this slot"}
	case "INGRESS_SLOT_UNKNOWN":
		return &httpErr{http.StatusNotFound, code, "the ingress tree has no such slot or entry"}
	case "INGRESS_HOLD_EXPIRY":
		return &httpErr{http.StatusUnprocessableEntity, code, "until must be in the future and at most a day ahead"}
	case "INGRESS_HOLD_UNAVAILABLE":
		return &httpErr{http.StatusServiceUnavailable, code, "the node's ingress cannot take the hold now"}
	}
	return &httpErr{http.StatusConflict, code, "the node refused the hold"}
}

// POST /nodes/{node}/ingress-holds {slot, entry?, hold, until?, reason?} →
// ingress-slot-hold stop (hold true; until, Unix seconds, required, at most
// a day ahead) or resume (hold false). No op and no Raft: the node answers
// at once with that node's holds as GET /ingress/holds?node= does. A
// refusal is 403 INGRESS_NOT_OWNER, 404 INGRESS_SLOT_UNKNOWN, 422
// INGRESS_HOLD_EXPIRY or 503 INGRESS_HOLD_UNAVAILABLE.
func (s *Server) handleIngressHoldChange(w http.ResponseWriter, r *http.Request, ws *webSession) {
	var req struct {
		Slot   string `json:"slot"`
		Entry  string `json:"entry,omitempty"`
		Hold   *bool  `json:"hold"`
		Until  int64  `json:"until,omitempty"`
		Reason string `json:"reason,omitempty"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	op := control.IngressSlotHold{Node: r.PathValue("node"), Action: "resume", Slot: req.Slot, Entry: req.Entry, Reason: req.Reason}
	if req.Hold != nil && *req.Hold {
		op.Action, op.ExpiresAt = "stop", req.Until
	} else if req.Until != 0 {
		writeError(w, http.StatusUnprocessableEntity, "invalid", "until is only for hold true")
		return
	}
	if req.Hold == nil || !op.Valid() {
		writeError(w, http.StatusUnprocessableEntity, "invalid", "slot and hold are required; hold true needs until")
		return
	}
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (ingressHoldsView, error) {
		v := ingressHoldsView{Items: []ingressHoldView{}, States: []ingressSlotStateView{}, Nodes: []ingressHoldNode{}}
		res, err := c.IngressSlotHold(ctx, op)
		if err != nil {
			return v, err
		}
		if res.Code != "" {
			return v, ingressHoldRefusal(res.Code)
		}
		v.add(res)
		v.sort()
		return v, nil
	})
}
