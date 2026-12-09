// SPDX-License-Identifier: Apache-2.0

package control

import (
	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/ingress"
)

// IngressSlotHold is a temporary stop (or its end) of one slot, or one
// entry of it, on one node (devel/design/ingress-tree/operations.md, 켜기·
// 끄기 두 가지). It never goes through Raft: the node checks the session
// against its own committed state and applies it at once, so it works
// without a quorum (tech lead decision 5).
type IngressSlotHold struct {
	// Node is the member whose ingress takes it.
	Node string
	// Action is stop, resume or list (list: the node's live holds the
	// session may see; Slot and Entry empty).
	Action string
	Slot   string `json:",omitempty"`
	Entry  string `json:",omitempty"`
	// ExpiresAt (unix seconds) ends a stop: required, at most a day ahead.
	ExpiresAt int64  `json:",omitempty"`
	Reason    string `json:",omitempty"`
}

// Valid checks the shape.
func (h IngressSlotHold) Valid() bool {
	if !validID(h.Node) || len(h.Reason) > 1024 {
		return false
	}
	switch h.Action {
	case "list":
		return h.Slot == "" && h.Entry == "" && h.ExpiresAt == 0 && h.Reason == ""
	case "stop":
		return h.Slot != "" && len(h.Slot) <= 64 && len(h.Entry) <= 64 && h.ExpiresAt > 0
	case "resume":
		return h.Slot != "" && len(h.Slot) <= 64 && len(h.Entry) <= 64 && h.ExpiresAt == 0
	}
	return false
}

// IngressSlotHoldResult is the node's answer: Code is "" when applied,
// else a refusal (INGRESS_SLOT_UNKNOWN, INGRESS_HOLD_EXPIRY,
// INGRESS_NOT_OWNER, INGRESS_HOLD_UNAVAILABLE). Holds are the node's live
// holds the session may see, after the change.
type IngressSlotHoldResult struct {
	Schema uint8
	Node   string
	Action string
	Code   string             `json:",omitempty"`
	Holds  []ingress.SlotHold `json:",omitempty"`
	// States are the slots the session may see that take no traffic on
	// this node now, with why (off, held, no-target); the rest are on.
	States []ingress.SlotState `json:",omitempty"`
	// Tree is the tree revision this node serves.
	Tree uint64 `json:",omitempty"`
}

// Valid checks the shape.
func (r IngressSlotHoldResult) Valid() bool {
	return r.Schema == 1 && validID(r.Node) && (r.Action == "list" || r.Action == "stop" || r.Action == "resume") && len(r.Holds) <= 4096 && len(r.States) <= 65536
}

// AuthorizeIngressSlotHold checks that session may stop and resume slot:
// a cluster manager for any slot, a tenant's route manager for that
// tenant's slots (the slot control rule). A slot the tree no longer has
// takes a cluster manager (lifting a stale hold).
func (p Policy) AuthorizeIngressSlotHold(s state.State, session access.Session, at int64, slot string) error {
	current, err := p.Current(s)
	if err != nil {
		return err
	}
	c, err := current.Catalog(s)
	if err != nil {
		return err
	}
	issuer := current.Issuer(session.Issuer)
	if c.AuthorizeSession(session, current.Cluster, issuer, at, "", access.ManageCluster, "") == nil {
		return nil
	}
	book, err := current.IngressTree(s)
	if err != nil {
		return err
	}
	sl, ok := book.Tree.Slots[slot]
	if !ok {
		return access.ErrDenied
	}
	scope := ingressScopeOf(sl.Owner)
	if scope == IngressClusterScope {
		return access.ErrDenied
	}
	return c.AuthorizeSession(session, current.Cluster, issuer, at, scope, access.ManageRoutes, "")
}

// IngressSlotKnown reports whether the committed tree has slot (and entry,
// when given).
func (p Policy) IngressSlotKnown(s state.State, slot, entry string) bool {
	book, err := p.IngressTree(s)
	if err != nil {
		return false
	}
	sl, ok := book.Tree.Slots[slot]
	if !ok || entry == "" {
		return ok
	}
	for _, e := range sl.Entries {
		if e.ID == entry {
			return true
		}
	}
	return false
}
