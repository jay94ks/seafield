// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"slices"

	"github.com/jay94ks/seafield/internal/deployment"
)

// AppDeclaration is what the export of an app carries: the submitted app
// document of its newest version, which is what a new cluster deploys again.
// It reads the stored row only; nothing here changes the book.
type AppDeclaration struct {
	Tenant, App string
	Revision    uint64
	// Standalone: the app record behind a standalone container, which has no
	// app document.
	Standalone bool
	// Down: the app was taken down and is not running.
	Down bool
	// Body is the submitted document of the newest version. Empty when the
	// original was not retained.
	Body []byte
	// Overlays are the field overlays of the newest version, and LocalBody its
	// local services document, both stored data a redeploy of Body needs.
	Overlays  []AppFieldOverlay
	LocalBody []byte
	// DefaultNode is the server (its ID) that services naming none were placed
	// on when the newest version was planned. Empty when none was given, or
	// when the plan of that document is no longer kept (a taken down app
	// without continuous delivery).
	DefaultNode string
	// Deployment is the app's deployment ID.
	Deployment string
	// CD is the continuous delivery of the app when it is on.
	CD *AppDeclarationCD
	// CDOff: continuous delivery is off but still holds a source or approvers,
	// which are not carried.
	CDOff bool
	// Images is what each running Task that names a tag runs.
	Images []deployment.RunningImage
}

// AppDeclarationCD is what continuous delivery holds apart from the document
// of the newest version: the policy, the pause and the approvers.
type AppDeclarationCD struct {
	Policy    deployment.DeliveryDeclaration
	Paused    bool     `json:",omitempty"`
	Approvers []string `json:",omitempty"` // user IDs
}

// Declarations lists every app of the book in key order.
func (a Apps) Declarations() []AppDeclaration {
	keys := make([]string, 0, len(a.entries))
	for k := range a.entries {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]AppDeclaration, 0, len(keys))
	for _, k := range keys {
		e := a.entries[k]
		scope := e.Inventory.Scope()
		d := AppDeclaration{Tenant: scope.Tenant, App: scope.App, Deployment: scope.Deployment, Standalone: e.Standalone != nil, Down: e.Down != nil}
		if e.Down == nil {
			d.Images = e.Inventory.RunningImages()
		}
		if n := len(e.Versions); n > 0 {
			v := e.Versions[n-1]
			d.Revision = v.Revision
			d.Body = bytes.Clone(v.Body)
			d.Overlays = slices.Clone(v.Overlays)
			d.LocalBody = bytes.Clone(v.LocalBody)
			d.DefaultNode = declaredDefaultNode(e, v.Body)
		}
		if delivery := e.Delivery; delivery != nil && delivery.Policy().Enabled {
			d.CD = &AppDeclarationCD{Policy: delivery.Policy(), Paused: delivery.Paused(), Approvers: delivery.Approvers()}
		} else if delivery != nil {
			d.CDOff = delivery.Policy().Source.Repository != "" || len(delivery.Approvers()) != 0
		}
		out = append(out, d)
	}
	return out
}

// declaredDefaultNode reads the default server of the plan that compiled body:
// the running execution's, else the continuous delivery's accepted one. A plan
// of another document says nothing about body.
func declaredDefaultNode(e appEntry, body []byte) string {
	if len(body) == 0 {
		return ""
	}
	if execution, ok := e.Inventory.Execution(); ok {
		if doc := execution.Blueprint().OriginalDocument(); doc != nil && bytes.Equal(doc.Body, body) {
			return doc.DefaultNode
		}
	}
	if e.Delivery != nil {
		if plan, ok := e.Delivery.AcceptedPlan(); ok {
			if doc := plan.OriginalDocument(); doc != nil && bytes.Equal(doc.Body, body) {
				return doc.DefaultNode
			}
		}
	}
	return ""
}
