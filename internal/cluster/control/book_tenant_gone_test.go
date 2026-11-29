// SPDX-License-Identifier: Apache-2.0

package control

import (
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
)

func TestTenantGoneWritesJoinsBooks(t *testing.T) {
	list := []*Book{
		{Key: "a"},
		{Key: "b", TenantGone: func(Policy, state.State, access.Catalog) (map[string][]byte, state.Code) {
			return map[string][]byte{"b/tenant/x": nil}, state.Applied
		}},
		{Key: "c", TenantGone: func(Policy, state.State, access.Catalog) (map[string][]byte, state.Code) {
			return nil, state.Applied
		}},
	}
	c := access.Catalog{}
	writes, code := tenantGoneWrites(Policy{}, state.State{}, c, list)
	if code != state.Applied || len(writes) != 1 || writes["b/tenant/x"] != nil {
		t.Fatalf("writes = %v %v", writes, code)
	}
	if _, ok := writes["b/tenant/x"]; !ok {
		t.Fatal("delete write missing")
	}
	if _, code := tenantGoneWrites(Policy{}, state.State{}, c, []*Book{{Key: "e", TenantGone: func(Policy, state.State, access.Catalog) (map[string][]byte, state.Code) {
		return map[string][]byte{"b/tenant/x": nil}, state.Applied
	}}}); code != state.Invalid {
		t.Fatalf("foreign key write = %v", code)
	}
	list = append(list, &Book{Key: "d", TenantGone: func(Policy, state.State, access.Catalog) (map[string][]byte, state.Code) {
		return nil, state.Invalid
	}})
	if _, code := tenantGoneWrites(Policy{}, state.State{}, c, list); code != state.Invalid {
		t.Fatalf("refusal = %v", code)
	}
}
