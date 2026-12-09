// SPDX-License-Identifier: Apache-2.0

package sfc

import (
	"context"
	"slices"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/ingress"
)

// IngressSlotHold models a node's holds: a system admin stops and resumes
// any slot (the fake has no tenant route managers here), a stop needs an
// expiry at most a day ahead, and every answer lists the node's holds.
func (c *fakeConn) IngressSlotHold(ctx context.Context, op control.IngressSlotHold) (control.IngressSlotHoldResult, error) {
	const m = "ingress-slot-hold"
	user, err := c.lockSession(ctx, m)
	if err != nil {
		return control.IngressSlotHoldResult{}, err
	}
	defer c.unlock()
	if !op.Valid() {
		return control.IngressSlotHoldResult{}, fail(m, CodeInvalid, "")
	}
	w := c.f.w
	if !w.knownNode(op.Node) {
		return control.IngressSlotHoldResult{}, fail(m, CodeDenied, "")
	}
	out := control.IngressSlotHoldResult{Schema: 1, Node: op.Node, Action: op.Action, Tree: 1}
	admin := w.admin(user)
	now := c.f.clock().Unix()
	same := func(h ingress.SlotHold) bool { return h.Slot == op.Slot && h.Entry == op.Entry }
	switch {
	case op.Action != "list" && !admin:
		out.Code = "INGRESS_NOT_OWNER"
	case op.Action == "stop" && (op.ExpiresAt <= now || op.ExpiresAt > now+ingress.SlotHoldMax):
		out.Code = "INGRESS_HOLD_EXPIRY"
	case op.Action == "stop":
		if w.slotHolds == nil {
			w.slotHolds = map[string][]ingress.SlotHold{}
		}
		holds := slices.DeleteFunc(w.slotHolds[op.Node], same)
		w.slotHolds[op.Node] = append(holds, ingress.SlotHold{Slot: op.Slot, Entry: op.Entry, Until: uint64(op.ExpiresAt), At: uint64(now), By: user, Reason: op.Reason})
	case op.Action == "resume":
		w.slotHolds[op.Node] = slices.DeleteFunc(w.slotHolds[op.Node], same)
	}
	if admin {
		for _, h := range w.slotHolds[op.Node] {
			if int64(h.Until) > now {
				out.Holds = append(out.Holds, h)
				out.States = append(out.States, ingress.SlotState{Slot: h.Slot, State: "held"})
			}
		}
	}
	return out, nil
}
