// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/json"

	"github.com/jay94ks/seafield/internal/deployment"
)

// appHeld is what a begin-app entry replaced in the row of an app whose
// deploy it holds for image tags (buildinfo.AppHeldReplanV1). A deploy that
// ends while held gives it back: the execution before it goes on under the
// acceptance it had. It lasts no longer than the hold.
type appHeld struct {
	Origin     UserOperation
	Sync       *AppDeliverySync `json:",omitempty"`
	Delivery   json.RawMessage  `json:",omitempty"` // without its Inventory
	CDDecision *AppCDDecision   `json:",omitempty"`
}

// heldRow is the part of entry that a begin-app may replace.
func heldRow(entry appEntry) (*appHeld, error) {
	h := &appHeld{Origin: entry.Origin, Sync: entry.Sync, CDDecision: entry.CDDecision}
	if entry.Delivery != nil {
		raw, err := entry.Delivery.Detached()
		if err != nil {
			return nil, err
		}
		h.Delivery = raw
	}
	return h, nil
}

// leftHold is entry after a report resolved its held deploy's tags. When the
// deploy ended (the execution is previous again) the row is as before it, with
// the revisions counting on. A file that had turned CD off leaves it on again;
// the input it had fetched is gone and is fetched again.
func (e appEntry) leftHold(previous string) (appEntry, error) {
	held := e.Held
	e.Held = nil
	execution, ok := e.Inventory.Execution()
	if held == nil || !ok || execution.ActiveOperation() != previous {
		return e, nil
	}
	e.Origin, e.Sync, e.CDDecision, e.Delivery = held.Origin, held.Sync, held.CDDecision, nil
	if held.Delivery != nil {
		d, err := deployment.AttachDelivery(held.Delivery, e.Inventory)
		if err != nil {
			return e, err
		}
		e.Delivery, e.Inventory = &d, d.Inventory()
	}
	return e, nil
}
