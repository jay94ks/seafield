// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"bytes"
	"encoding/json"
)

// StoredAppRefusal names why a stored app row (its delivery, or its
// inventory when there is no delivery) does not decode, or "" when it
// does. Local diagnostics only: DecodeDelivery and DecodeInventory stay the
// checks, and this names their first failing one.
func StoredAppRefusal(delivery, inventory []byte) string {
	if len(delivery) != 0 {
		var r deliveryRecord
		if json.Unmarshal(delivery, &r) != nil {
			return "DELIVERY_JSON"
		}
		d := Delivery{r}
		if bad := d.Inventory().ValidateRefusal(); bad != "" {
			return bad
		}
		if d.validate() != nil {
			return "DELIVERY"
		}
		if canonical, _ := json.Marshal(r); !bytes.Equal(delivery, canonical) {
			return "DELIVERY_CANONICAL"
		}
		return ""
	}
	var r inventoryRecord
	if json.Unmarshal(inventory, &r) != nil {
		return "INVENTORY_JSON"
	}
	if bad := (Inventory{d: r}).ValidateRefusal(); bad != "" {
		return bad
	}
	if _, err := DecodeInventory(inventory); err != nil {
		return "INVENTORY_DECODE"
	}
	return ""
}
