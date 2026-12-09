// SPDX-License-Identifier: Apache-2.0

package api

import (
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/lifecycle"
)

// IngressTreeQuery reads the ingress tree of one scope: "-" (the cluster,
// cluster managers only) or a tenant (its Read).
type IngressTreeQuery struct{ Scope string }

func (q IngressTreeQuery) Valid() bool {
	return q.Scope == control.IngressClusterScope || lifecycle.ValidID(q.Scope)
}

// IngressTreeReply is the readable records at the book revision, and the
// book's root object revision.
type IngressTreeReply struct {
	View         control.IngressTreeView
	RootRevision uint64
}

// IngressTreePlanQuery runs a change against the committed tree without
// writing it (control.PlanIngressTree): Action is one of the book's
// actions, Expected the revision the change would be signed with.
type IngressTreePlanQuery struct {
	Action   string
	Change   control.IngressTreeChange
	Expected uint64
}

func (q IngressTreePlanQuery) Valid() bool {
	switch q.Action {
	case control.IngressTreeChangeAction, control.IngressSlotControlAction, control.IngressACMEAction:
	default:
		return false
	}
	return len(q.Change.Ops) > 0 && len(q.Change.Ops) <= 256
}

// IngressTreePlanReply is the plan: Revision the tree revision it would
// get, Changed the record IDs it would write (removed ones included) and
// Warnings. A refusal of the tree is not an error: Code is its INGRESS_*
// code, At the address or ID it is about and Why the detail; Changed and
// Warnings are then empty.
type IngressTreePlanReply struct {
	Revision uint64   `json:",omitempty"`
	Changed  []string `json:",omitempty"`
	Warnings []string `json:",omitempty"`
	Code     string   `json:",omitempty"`
	At       string   `json:",omitempty"`
	Why      string   `json:",omitempty"`
}

var (
	IngressTreeMethod     = Method[IngressTreeQuery, IngressTreeReply]{Name: "ingress-tree"}
	IngressTreePlanMethod = Method[IngressTreePlanQuery, IngressTreePlanReply]{Name: "ingress-tree-plan"}
)
