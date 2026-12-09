// SPDX-License-Identifier: Apache-2.0

package control

import (
	"reflect"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// AppIngressSlotChange is one ingress tree slot an app diff would change:
// the plan's x-sfc.ingress lines turned into Auto slots, compared with the
// Auto slots the app has in the committed tree. Unchanged slots are left
// out.
type AppIngressSlotChange struct {
	// Change is "add", "change" or "remove".
	Change  string
	Address tree.Address
	// Entries are the slot's entries after the deploy (none for remove).
	Entries []tree.Entry `json:",omitempty"`
	// Before are the entries now (change and remove).
	Before []tree.Entry `json:",omitempty"`
	// Manual: a hand-made slot is at the address, so the deploy's Auto sync
	// stops with INGRESS_MANUAL_CONFLICT.
	Manual bool `json:",omitempty"`
}

// appIngressSlotChanges previews what deploying plan does to the app's Auto
// slots. standalone names the progressive app's container ("" for an app).
func (p Policy) appIngressSlotChanges(s state.State, plan deployment.Blueprint, standalone string) ([]AppIngressSlotChange, error) {
	// The preview shows weights as the deploy gets them (and refuses what
	// weights mode refuses).
	want, err := plan.IngressAutoSlots(standalone, true)
	if err != nil {
		return nil, err
	}
	scope := plan.Scope()
	return p.ingressSlotChanges(s, scope.Tenant, scope.App, want)
}

func standaloneName(r AppPlanRequest) string {
	if r.Standalone == nil {
		return ""
	}
	return r.Standalone.Name
}

// planIngressWeights refuses what weights mode refuses (mixed weights, a
// weight with a balance method), and any weight at all with
// NoIngressWeights. It also refuses a path at or under /.seafield.
func planIngressWeights(plan deployment.Blueprint, standalone string, opt AppPlanOptions) error {
	slots, err := plan.IngressAutoSlots(standalone, true)
	if err != nil {
		return err
	}
	if err := deployment.IngressSeafieldRefusal(slots); err != nil {
		return err
	}
	return ingressWeightsAllowed(slots, opt)
}

func ingressWeightsAllowed(slots []deployment.IngressAutoSlot, opt AppPlanOptions) error {
	if !opt.NoIngressWeights {
		return nil
	}
	for _, sl := range slots {
		if sl.Rotation != nil {
			return deployment.IngressWeightRefusal(deployment.IngressWeightNeedsV3)
		}
	}
	return nil
}

// ingressSlotChanges compares the Auto slots want with the ones app has in
// the committed tree.
func (p Policy) ingressSlotChanges(s state.State, tenant, app string, want []deployment.IngressAutoSlot) ([]AppIngressSlotChange, error) {
	book, err := p.IngressTree(s)
	if err != nil {
		return nil, err
	}
	owner := tree.Owner{Kind: tree.OwnerApp, Tenant: tenant, App: app}
	ours := func(sl tree.Slot) bool { return sl.Owner == owner && sl.Auto != nil }
	var out []AppIngressSlotChange
	wanted := map[string]bool{}
	for _, w := range want {
		id := tree.SlotID(w.Address, false, "")
		wanted[id] = true
		have, ok := book.Tree.Slots[id]
		switch {
		case !ok:
			out = append(out, AppIngressSlotChange{Change: "add", Address: w.Address, Entries: w.Entries})
		case have.Auto == nil:
			out = append(out, AppIngressSlotChange{Change: "change", Address: w.Address, Entries: w.Entries, Before: have.Entries, Manual: true})
		case !ours(have) || !sameEntries(have.Entries, w.Entries):
			out = append(out, AppIngressSlotChange{Change: "change", Address: w.Address, Entries: w.Entries, Before: have.Entries})
		}
	}
	for id, sl := range book.Tree.Slots {
		if ours(sl) && !wanted[id] {
			out = append(out, AppIngressSlotChange{Change: "remove", Address: sl.Address, Before: sl.Entries})
		}
	}
	slices.SortFunc(out, func(a, b AppIngressSlotChange) int { return strings.Compare(a.Address.String(), b.Address.String()) })
	return out, nil
}

// sameEntries compares entries by ID and target (on/off and weight are the
// slot's own state, which a deploy keeps).
func sameEntries(have, want []tree.Entry) bool {
	if len(have) != len(want) {
		return false
	}
	for i := range want {
		if have[i].ID != want[i].ID || !reflect.DeepEqual(have[i].Target, want[i].Target) {
			return false
		}
	}
	return true
}
