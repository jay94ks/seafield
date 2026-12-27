// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// IngressAutoSlot is one address an app's x-sfc.ingress lines ask for in the
// ingress tree, with the entries those lines send there (two lines with the
// same address are two entries of one slot). The tree book turns these into
// the app's Auto records (devel/design/ingress-mappable-slots.md, app.yaml와
// 자동 구성 표시; handoff 2.A).
type IngressAutoSlot struct {
	Address tree.Address
	Entries []tree.Entry
	// Rotation is weighted when the lines of the address give weights
	// (weights mode).
	Rotation *tree.Rotation `json:",omitempty"`
	// Gateways is the gateway kind of each entry by ID: "external", "local",
	// or "both" when its lines name both or none. The tree does not carry
	// it; the ingress nodes read it from the app record.
	Gateways map[string]string `json:"-"`
}

// IngressAutoSlots are the addresses of the app's settled ingress step: the
// committed ingress declaration it last applied, not the plan still
// running, so the tree follows the deployment step by step and a down or a
// removal (no settled claim) asks for none. standalone names the progressive
// app's standalone container ("" for an app); its entries target it instead
// of a service. weights turns the lines' weight into
// entry weights and a weighted rotation; without it they are ignored, as
// the builds before v3 do.
func (a Inventory) IngressAutoSlots(standalone string, weights bool) ([]IngressAutoSlot, error) {
	decls, err := a.settledIngress()
	if err != nil {
		return nil, err
	}
	return ingressAutoSlotsOf(a.d.Tenant, a.d.App, standalone, decls, weights)
}

// IngressRouteLimits are the `limits` of the app's settled ingress lines,
// keyed by the tree slot each line's address has.
func (a Inventory) IngressRouteLimits() (map[string]ingress.RouteLimits, error) {
	decls, err := a.settledIngress()
	if err != nil {
		return nil, err
	}
	out := map[string]ingress.RouteLimits{}
	for _, d := range decls {
		for _, r := range d.Routes {
			if r.Limits == nil {
				continue
			}
			address, err := ingressAutoAddress(r)
			if err != nil {
				return nil, err
			}
			out[tree.SlotID(address, false, "")] = *r.Limits
		}
	}
	return out, nil
}

// IngressLineGateways are the gateway kinds of the app's settled ingress
// lines, by tree slot and entry (IngressAutoSlot.Gateways).
func (a Inventory) IngressLineGateways(standalone string) (map[string]map[string]string, error) {
	slots, err := a.IngressAutoSlots(standalone, false)
	if err != nil {
		return nil, err
	}
	out := map[string]map[string]string{}
	for _, s := range slots {
		out[tree.SlotID(s.Address, false, "")] = s.Gateways
	}
	return out, nil
}

func (a Inventory) settledIngress() ([]IngressDeclaration, error) {
	var decls []IngressDeclaration
	for _, c := range a.d.Claims {
		if c.Step.Kind != "ingress" || !IngressStepKey(c.Step.Key, a.d.Tenant, a.d.App, c.Step.Node) || c.Removed || c.Retained || c.Removal != nil || c.Result.Code != state.Applied || a.ClosingLine(c.Step.Key) {
			continue
		}
		var d IngressDeclaration
		if json.Unmarshal(c.Step.Goal, &d) != nil {
			return nil, ErrInputs
		}
		decls = append(decls, d)
	}
	return decls, nil
}

// ingressAutoSlotsOf joins the slots of an app's listener steps (one per
// server its lines name): two servers' lines at one address are entries of
// one slot.
func ingressAutoSlotsOf(tenant, app, standalone string, decls []IngressDeclaration, weights bool) ([]IngressAutoSlot, error) {
	switch len(decls) {
	case 0:
		return nil, nil
	case 1:
		return ingressAutoSlots(tenant, app, standalone, decls[0], weights)
	}
	joined := decls[0]
	joined.Routes = nil
	for _, d := range decls {
		if len(d.Routes) == 0 {
			return nil, ErrInputs
		}
		joined.Routes = append(joined.Routes, d.Routes...)
	}
	return ingressAutoSlots(tenant, app, standalone, joined, weights)
}

// IngressAutoSlots are the addresses this plan's ingress step asks for,
// for the app diff preview (the tree follows the settled step instead).
func (b Blueprint) IngressAutoSlots(standalone string, weights bool) ([]IngressAutoSlot, error) {
	var decls []IngressDeclaration
	for _, s := range b.d.Steps {
		if s.Kind != "ingress" || !IngressStepKey(s.Key, b.d.Tenant, b.d.App, s.Node) {
			continue
		}
		var d IngressDeclaration
		if json.Unmarshal(s.Goal, &d) != nil {
			return nil, ErrInputs
		}
		decls = append(decls, d)
	}
	return ingressAutoSlotsOf(b.d.Tenant, b.d.App, standalone, decls, weights)
}

// IngressAutoSlotsOf is ingressAutoSlots for an app's declaration (tests
// and previews outside this package).
func IngressAutoSlotsOf(tenant, app string, d IngressDeclaration, weights bool) ([]IngressAutoSlot, error) {
	return ingressAutoSlots(tenant, app, "", d, weights)
}

// The refusals of weights mode (INVALID_INGRESS_ROUTE with a reason).
const (
	// IngressWeightMixed: some lines of one host/path give a weight and
	// some do not.
	IngressWeightMixed = "weight-mixed"
	// IngressWeightWithMethod: a line gives a weight and a balance method;
	// the weight already chooses the weighted rotation.
	IngressWeightWithMethod = "weight-with-method"
	// IngressWeightNeedsV3: a plan gives weights while weights mode is off
	// (AppPlanOptions.NoIngressWeights; never in 0.1.0, where weights are
	// the baseline). The code string is kept as it was.
	IngressWeightNeedsV3 = "weight-needs-ingress-tree-v3"
	// IngressWeightZero: a line writes `weight: 0` (refused when the yaml
	// is read; leave the key out for no weight).
	IngressWeightZero = "weight-zero"
)

// IngressWeightRefusal is the INVALID_INGRESS_ROUTE refusal with one of
// the reasons above.
func IngressWeightRefusal(reason string) error {
	return inputError("INVALID_INGRESS_ROUTE", "x-sfc.ingress "+reason)
}

// IngressSeafieldRefusal refuses a slot at or under /.seafield, Seafield's
// own static path (INGRESS_MAPPABLE_RESERVED). App plans call it before
// submission; reading the yaml and the FSM's begin-app do not, so an older
// app that wrote such a path still replays.
func IngressSeafieldRefusal(slots []IngressAutoSlot) error {
	for _, s := range slots {
		if tree.SeafieldReserved(s.Address.Path) {
			return inputError("INGRESS_MAPPABLE_RESERVED", "x-sfc.ingress "+s.Address.String())
		}
	}
	return nil
}

func ingressAutoSlots(tenant, app, standalone string, d IngressDeclaration, weights bool) ([]IngressAutoSlot, error) {
	routes := d.Routes
	if len(routes) == 0 {
		routes = []IngressRouteDeclaration{{Host: d.Host, Service: d.Backend.Service, Network: d.Backend.Network, Port: d.Backend.Port, HealthPath: d.Backend.HealthPath, Balance: d.Balance, Gateway: d.Gateway}}
	}
	var out []IngressAutoSlot
	for _, r := range routes {
		if r.Gateway == GatewayNone {
			continue
		}
		addr, err := ingressAutoAddress(r)
		if err != nil {
			return nil, err
		}
		target := tree.Target{Kind: tree.TargetApp, Tenant: tenant, Name: app, Service: r.Service, Port: r.Port, Network: r.Network, Health: r.HealthPath}
		if standalone != "" {
			target = tree.Target{Kind: tree.TargetStandalone, Tenant: tenant, Name: standalone, Port: r.Port, Network: r.Network, Health: r.HealthPath}
		}
		if r.Balance != nil {
			raw, err := json.Marshal(r.Balance)
			if err != nil {
				return nil, ErrInputs
			}
			target.Balance = raw
		}
		entry := tree.Entry{ID: tree.EntryID(target), Target: target}
		if weights {
			if r.Weight != 0 && r.Balance != nil && r.Balance.Method != "" {
				return nil, IngressWeightRefusal(IngressWeightWithMethod)
			}
			entry.Weight = r.Weight
		}
		i := slices.IndexFunc(out, func(s IngressAutoSlot) bool { return s.Address.String() == addr.String() })
		if i < 0 {
			out = append(out, IngressAutoSlot{Address: addr, Gateways: map[string]string{}})
			i = len(out) - 1
		}
		gateway := r.Gateway
		if last, ok := out[i].Gateways[entry.ID]; gateway == "" || ok && last != gateway {
			gateway = "both"
		}
		out[i].Gateways[entry.ID] = gateway
		if slices.ContainsFunc(out[i].Entries, func(e tree.Entry) bool { return e.ID == entry.ID }) {
			continue
		}
		out[i].Entries = append(out[i].Entries, entry)
	}
	if weights {
		// A host/path's lines all give a weight (a weighted slot) or none do.
		for i := range out {
			given := 0
			for _, e := range out[i].Entries {
				if e.Weight != 0 {
					given++
				}
			}
			if given != 0 && given != len(out[i].Entries) {
				return nil, IngressWeightRefusal(IngressWeightMixed)
			}
			if given != 0 {
				out[i].Rotation = &tree.Rotation{Method: "weighted"}
			}
		}
	}
	slices.SortFunc(out, func(a, b IngressAutoSlot) int { return strings.Compare(a.Address.String(), b.Address.String()) })
	return out, nil
}

// ingressAutoAddress is the tree address of one ingress line: its host,
// ports and path.
func ingressAutoAddress(r IngressRouteDeclaration) (tree.Address, error) {
	return r.Address()
}
