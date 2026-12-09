// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/sha256"
	"sync"

	"github.com/jay94ks/seafield/internal/deployment"
)

// decodeInventoryOnce is deployment.DecodeInventory memoized by the exact
// stored bytes. Every app command rewrites the apps book, and every node
// decoded every app's Inventory again on each Raft apply (twice: the event
// projection and the candidate check), though one command changes one app.
// On vps1's single vCPU that whole-book decode was the largest per-apply cost
// during an app deploy (lab 2026-12-08: "state validation slow", apps stage
// 216ms of a 386ms median). DecodeInventory is a pure function of its bytes
// (it rejects any non-canonical form), so the same bytes give the same
// Inventory; an Inventory is a value whose changes clone first, so sharing
// it is safe. Only successful decodes are kept; failures are decoded (and
// refused) each time. The cache is bounded and only changes cost.
func decodeInventoryOnce(raw []byte) (deployment.Inventory, error) {
	key := sha256.Sum256(raw)
	inventoryMemo.Lock()
	if v, ok := inventoryMemo.m[key]; ok {
		inventoryMemo.Unlock()
		return v, nil
	}
	inventoryMemo.Unlock()
	v, err := deployment.DecodeInventory(raw)
	if err != nil {
		return v, err
	}
	inventoryMemo.Lock()
	if inventoryMemo.m == nil || len(inventoryMemo.m) >= 4*maxApps {
		inventoryMemo.m = map[[32]byte]deployment.Inventory{}
	}
	inventoryMemo.m[key] = v
	inventoryMemo.Unlock()
	return v, nil
}

var inventoryMemo struct {
	sync.Mutex
	m map[[32]byte]deployment.Inventory
}
