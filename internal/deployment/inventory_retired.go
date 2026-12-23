// SPDX-License-Identifier: Apache-2.0

package deployment

// NewRetiredInventory is the inventory of an app that is declared and not
// running: no claims, no execution, and one "Retired" operation in the
// history, which stands for the operation that declared it. An app registered
// from an export starts this way; an ordinary deploy takes it up from there.
func NewRetiredInventory(cluster [32]byte, tenant, app, deployment string, operation OperationSummary) (Inventory, error) {
	i, err := NewInventory(cluster, tenant, app, deployment)
	if err != nil {
		return Inventory{}, err
	}
	operation.Status, operation.Failed = "Retired", false
	i.d.History = []OperationSummary{operation}
	if err := i.validate(); err != nil {
		return Inventory{}, err
	}
	return i, nil
}
