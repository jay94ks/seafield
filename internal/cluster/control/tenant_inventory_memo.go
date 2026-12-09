// SPDX-License-Identifier: Apache-2.0

package control

import (
	"slices"
	"sync"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/config"
)

// tenantInventories remembers the last few non-freezing tenantInventory
// results. While a tenant retires, every owner node asks the leader for its
// retirement work every 2s, and each answer rebuilt the whole tenant census
// from the stored books (lab 2026-11-30 jay2 leader: ~27% of its sfcd CPU).
// The census is a pure function of the exact immutable object tree, the
// index, the module epoch, the Policy inputs and the tenant, so a hit is the
// same computation. Policy.ID does not cover Issuers; the census never reads
// them. Results are flat values and are cloned on the way in and out.
// Failures are never kept; eviction changes cost only.
var tenantInventories = &tenantInventoryMemo{}

const tenantInventoryMemoSize = 8

type tenantInventoryKey struct {
	policy       [32]byte
	genesis      config.Peer
	tree         state.ObjectsID
	index, epoch uint64
	tenant       string
}

type tenantInventoryEntry struct {
	key     tenantInventoryKey
	targets []access.RetirementTarget
}

type tenantInventoryMemo struct {
	mu      sync.Mutex
	entries []tenantInventoryEntry // most recent last
}

func (m *tenantInventoryMemo) get(k tenantInventoryKey) ([]access.RetirementTarget, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := len(m.entries) - 1; i >= 0; i-- {
		if m.entries[i].key == k {
			return slices.Clone(m.entries[i].targets), true
		}
	}
	return nil, false
}

func (m *tenantInventoryMemo) put(k tenantInventoryKey, targets []access.RetirementTarget) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, e := range m.entries {
		if e.key == k {
			m.entries = append(m.entries[:i], m.entries[i+1:]...)
			break
		}
	}
	if len(m.entries) >= tenantInventoryMemoSize {
		m.entries = append(m.entries[:0:0], m.entries[1:]...)
	}
	m.entries = append(m.entries, tenantInventoryEntry{k, slices.Clone(targets)})
}
