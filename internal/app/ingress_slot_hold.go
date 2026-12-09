// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"fmt"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/eventlog"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/logsub"
	"github.com/jay94ks/seafield/internal/sfcp"
)

// ingressSlotHold serves a user's hold for this node. A hold for another
// node never reaches here: userauth relays the user's signed request to
// the node named (ingressSlotHoldPeer), so no member can stand in for the
// user. No quorum is needed on either side.
func (r *Runtime) ingressSlotHold(_ context.Context, session access.Session, op control.IngressSlotHold) (control.IngressSlotHoldResult, error) {
	return r.ingressSlotHoldLocal(session, op)
}

// ingressSlotHoldPeer is the current member peer of node, or local when
// node is this server.
func (r *Runtime) ingressSlotHoldPeer(ctx context.Context, node string) (sfcp.Peer, bool, error) {
	if r.installation != nil && node == r.installation.record.Root.Self.ID {
		return sfcp.Peer{}, true, nil
	}
	view, err := r.Engine().Read(ctx, false)
	if err != nil {
		return sfcp.Peer{}, false, err
	}
	d, err := r.controlPolicy.Members(view.State)
	if err != nil {
		return sfcp.Peer{}, false, err
	}
	entry, ok := d.Entry(node)
	key, keyErr := identity.ParseKey(entry.CurrentPeer().Key)
	if !ok || keyErr != nil {
		return sfcp.Peer{}, false, sfcp.ErrAdmission
	}
	peer, ok := r.Mesh.Peer(sfcp.Identity(key))
	if !ok || !peer.Member || peer.ID != node {
		return sfcp.Peer{}, false, sfcp.ErrAdmission
	}
	if !r.Mesh.Connected(peer.Key) {
		return sfcp.Peer{}, false, fmt.Errorf("%w: %s", sfcp.ErrNotConnected, peer.ID)
	}
	return peer, false, nil
}

// ingressSlotHoldLocal checks the session against this node's committed
// state and applies the hold to this node's ingress.
func (r *Runtime) ingressSlotHoldLocal(session access.Session, op control.IngressSlotHold) (control.IngressSlotHoldResult, error) {
	if r.installation == nil || !op.Valid() || op.Node != r.installation.record.Root.Self.ID {
		return control.IngressSlotHoldResult{}, sfcp.ErrAdmission
	}
	out := control.IngressSlotHoldResult{Schema: 1, Node: op.Node, Action: op.Action}
	if r.ingress == nil {
		out.Code = "INGRESS_HOLD_UNAVAILABLE"
		return out, nil
	}
	view, err := r.Engine().Read(r.ctx, false)
	if err != nil {
		return control.IngressSlotHoldResult{}, err
	}
	now := time.Now().Unix()
	visible := func(slot string) bool {
		return r.controlPolicy.AuthorizeIngressSlotHold(view.State, session, now, slot) == nil
	}
	if op.Action != "list" && !visible(op.Slot) {
		out.Code = "INGRESS_NOT_OWNER"
		return out, nil
	}
	user := session.User
	switch op.Action {
	case "stop":
		if !r.controlPolicy.IngressSlotKnown(view.State, op.Slot, op.Entry) {
			out.Code = "INGRESS_SLOT_UNKNOWN"
			break
		}
		if op.ExpiresAt <= now || op.ExpiresAt > now+ingress.SlotHoldMax {
			out.Code = "INGRESS_HOLD_EXPIRY"
			break
		}
		if err := r.ingress.HoldSlot(ingress.SlotHold{Slot: op.Slot, Entry: op.Entry, Until: uint64(op.ExpiresAt), By: user, Reason: op.Reason}); err != nil {
			out.Code = "INGRESS_HOLD_UNAVAILABLE"
			break
		}
		r.recordIngressSlotHold("ingress-slot-held", op, user)
	case "resume":
		if err := r.ingress.ResumeSlot(op.Slot, op.Entry); err != nil {
			out.Code = "INGRESS_HOLD_UNAVAILABLE"
			break
		}
		r.recordIngressSlotHold("ingress-slot-resumed", op, user)
	}
	for _, h := range r.ingress.SlotHolds() {
		if visible(h.Slot) {
			out.Holds = append(out.Holds, h)
		}
	}
	for _, st := range r.ingress.TreeSlotStates() {
		if visible(st.Slot) {
			out.States = append(out.States, st)
		}
	}
	out.Tree = r.ingress.TreeRevision()
	return out, nil
}

// recordIngressSlotHold leaves who held or resumed a slot, when and why, in
// the signed event log every server keeps (only the record is shared, as
// for the node firewall).
func (r *Runtime) recordIngressSlotHold(kind string, op control.IngressSlotHold, user string) {
	if r.events == nil {
		return
	}
	if len(user) > 63 {
		user = user[:63]
	}
	now := uint64(time.Now().UnixMilli())
	e := eventlog.Event{Kind: kind, Scope: "node", At: now, Target: eventlog.Target{Node: op.Node, RouteID: op.Slot}, Detail: eventlog.Detail{Actor: user, Reason: op.Reason, Operation: op.Entry, Value: uint64(max(op.ExpiresAt, 0))}}
	if _, err := r.events.Append(fmt.Sprintf("ingress-slot-hold/%s/%d", op.Slot, now), e, now); err != nil {
		logsub.Warnf(logsub.Ingress, "ingress slot hold event: error=%v", err)
	}
}
