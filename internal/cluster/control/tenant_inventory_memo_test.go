// SPDX-License-Identifier: Apache-2.0

package control

import (
	"reflect"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

// A remembered census is owned by each caller, keyed by the exact tree and
// tenant, and a freezing census never reads or fills it.
func TestTenantInventoryMemo(t *testing.T) {
	s, _ := state.New("admin")
	m := &tenantInventoryMemo{}
	key := tenantInventoryKey{policy: [32]byte{1}, tree: s.ObjectsID(), index: s.Index(), epoch: s.ModuleEpoch(), tenant: "a"}
	m.put(key, []access.RetirementTarget{{Tenant: "a", Kind: "app", ID: "x"}})
	got, ok := m.get(key)
	if !ok || len(got) != 1 || got[0].ID != "x" {
		t.Fatal("miss", got, ok)
	}
	got[0].ID = "changed"
	if again, _ := m.get(key); again[0].ID != "x" {
		t.Fatal("a caller changed the remembered census")
	}
	other := key
	other.tenant = "b"
	if _, ok := m.get(other); ok {
		t.Fatal("another tenant hit")
	}
	other = key
	other.policy = [32]byte{2}
	if _, ok := m.get(other); ok {
		t.Fatal("another policy hit")
	}
	for i := 0; i < tenantInventoryMemoSize+1; i++ {
		k := key
		k.index = uint64(100 + i)
		m.put(k, nil)
	}
	if _, ok := m.get(key); ok || len(m.entries) != tenantInventoryMemoSize {
		t.Fatal("memo is not bounded", len(m.entries))
	}
}

// On a real tenant state the remembered census equals a fresh one for the
// same tree, so the FSM's census check cannot change; a freezing census
// neither reads nor fills the memo.
func TestTenantInventoryMemoSameTree(t *testing.T) {
	f, _, _ := observedTaskFixture(t, "local")
	tenantInventories = &tenantInventoryMemo{}
	t.Cleanup(func() { tenantInventories = &tenantInventoryMemo{} })
	fresh, err := f.p.tenantInventoryUncached(f.s, "tenant", false, false)
	if err != nil || len(fresh) == 0 {
		t.Fatal("fixture census", err, len(fresh))
	}
	first, err := f.p.tenantInventory(f.s, "tenant", false)
	if err != nil || !reflect.DeepEqual(first, fresh) || len(tenantInventories.entries) != 1 {
		t.Fatal("first census differs or was not kept", err)
	}
	first[0].ID = "changed"
	second, err := f.p.tenantInventory(f.s, "tenant", false)
	if err != nil || !reflect.DeepEqual(second, fresh) {
		t.Fatal("remembered census differs from a fresh one", err)
	}
	tenantInventories = &tenantInventoryMemo{}
	frozen, err := f.p.tenantInventory(f.s, "tenant", true)
	want, _ := f.p.tenantInventoryUncached(f.s, "tenant", true, false)
	if err != nil || !reflect.DeepEqual(frozen, want) || len(tenantInventories.entries) != 0 {
		t.Fatal("freezing census went through the memo", err, len(tenantInventories.entries))
	}
}
