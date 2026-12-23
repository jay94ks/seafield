// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"

	"github.com/jay94ks/seafield/internal/deployment"
)

// importedLayers gives what bringing an imported app up applies over its
// stored document: the services and fields it kept without continuous
// delivery. It applies to the app while down, as long as its newest version
// keeps them; deploying another document drops them. It also gives that
// version's document. It is nil for every other app and state.
func importedLayers(entry appEntry) (*deployment.ImportedLayers, []byte) {
	if entry.Adopted == nil || entry.Standalone != nil || entry.Delivery != nil || entry.Down == nil || len(entry.Versions) == 0 {
		return nil, nil
	}
	last := entry.Versions[len(entry.Versions)-1]
	if last.OverlayLength == 0 && last.LocalLength == 0 {
		return nil, nil
	}
	return &deployment.ImportedLayers{Local: last.LocalBody, Overlays: last.Overlays}, last.Body
}

// importedServicesNeedGrant reports whether the added services come back as
// the local services of a delivery: one this deployment restores or one its
// document declares.
func importedServicesNeedGrant(entry appEntry, declaresCD bool) bool {
	return declaresCD || entry.Adopted != nil && entry.Adopted.CD != nil && entry.LastVersion == 1
}

// importedPlan reports whether the plan carries the app's layers exactly, over
// exactly their document.
func importedPlan(entry appEntry, plan deployment.Blueprint) bool {
	layers, body := importedLayers(entry)
	doc := plan.OriginalDocument()
	if layers == nil || doc == nil || len(doc.Overrides) != 0 || !bytes.Equal(doc.Body, body) {
		return false
	}
	var got deployment.ImportedLayers
	if doc.Imported != nil {
		got = *doc.Imported
	}
	_, declaresCD := plan.DeliveryPolicy()
	if len(layers.Local) != 0 && importedServicesNeedGrant(entry, declaresCD) {
		if doc.LocalServices == nil || doc.LocalServices.Revision != 1 || len(got.Local) != 0 {
			return false
		}
		got.Local = doc.LocalServices.Body
	} else if doc.LocalServices != nil {
		return false
	}
	want, _ := json.Marshal(layers)
	have, _ := json.Marshal(&got)
	return bytes.Equal(want, have)
}

// AppBeginLocal names, in the signed begin-app of an imported app, the added
// services its delivery takes. It is that delivery's grant for them.
type AppBeginLocal struct {
	Digest   [32]byte
	Services []string
}

// BeginLocal is what the begin-app of a plan names: the added services the plan
// carries, or nil.
func BeginLocal(plan deployment.Blueprint) (*AppBeginLocal, error) {
	doc := plan.OriginalDocument()
	if doc == nil || doc.LocalServices == nil {
		return nil, nil
	}
	input, err := deployment.ParseApp(doc.LocalServices.Body)
	if err != nil {
		return nil, err
	}
	return &AppBeginLocal{Digest: doc.LocalServices.Digest, Services: slices.Sorted(maps.Keys(input.Services))}, nil
}
