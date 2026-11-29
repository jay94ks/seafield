// SPDX-License-Identifier: Apache-2.0

package control

import (
	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// standaloneIngressPlanRequest turns an ingress delta request into an
// ordinary standalone plan request over the accepted document: the stored
// body with the delta applied, the stored deployment, default node and mode.
// The caller then plans it like `standalone up` and submits it with
// standalone-up at r.Expected, so the reducer's checks are the same.
func (p Policy) standaloneIngressPlanRequest(s state.State, tenant string, r AppPlanRequest) (AppPlanRequest, error) {
	apps, err := p.readOnlyApps(s)
	if err != nil {
		return r, err
	}
	_, entry, exists := apps.standalone(tenant, r.Standalone.Name)
	if !exists || entry.Standalone == nil {
		return r, access.ErrDenied
	}
	if entry.Inventory.Revision() != r.Expected {
		return r, access.ErrConflict
	}
	x, accepted := entry.Inventory.Execution()
	if !accepted {
		return r, access.ErrConflict
	}
	doc := x.Blueprint().OriginalDocument()
	if doc == nil || doc.StandaloneName != r.Standalone.Name || len(doc.Body) == 0 {
		return r, access.ErrConflict
	}
	body, err := deployment.ApplyIngressDelta(doc.Body, *r.Ingress)
	if err != nil {
		return r, err
	}
	definition := *r.Standalone
	if definition.Mode == "" {
		definition.Mode = doc.StandaloneMode
	}
	if definition.Mode != doc.StandaloneMode {
		return r, access.ErrConflict
	}
	r.Standalone = &definition
	r.Document, r.Deployment, r.Node = body, entry.Inventory.Scope().Deployment, doc.DefaultNode
	return r, nil
}

// standaloneIngressOnly refuses an ingress delta plan that would touch any
// step but the standalone's ingress: the container must stay as it is.
func (p Policy) standaloneIngressOnly(s state.State, tenant string, expected uint64, plan deployment.Blueprint) error {
	apps, err := p.readOnlyApps(s)
	if err != nil {
		return err
	}
	i, exists := apps.Inventory(tenant, plan.Scope().App)
	if !exists || i.Revision() != expected {
		return access.ErrConflict
	}
	x, accepted := i.Execution()
	if !accepted {
		return access.ErrConflict
	}
	if key, ok := deployment.OnlyIngressDiffers(x.Blueprint(), plan); !ok {
		return &deployment.InputError{Code: "INGRESS_DELTA_RECREATES", Path: key}
	}
	return nil
}
