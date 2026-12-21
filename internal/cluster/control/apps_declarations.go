// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"slices"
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
		d := AppDeclaration{Tenant: scope.Tenant, App: scope.App, Standalone: e.Standalone != nil, Down: e.Down != nil}
		if n := len(e.Versions); n > 0 {
			v := e.Versions[n-1]
			d.Revision = v.Revision
			d.Body = bytes.Clone(v.Body)
			d.Overlays = slices.Clone(v.Overlays)
			d.LocalBody = bytes.Clone(v.LocalBody)
		}
		out = append(out, d)
	}
	return out
}
