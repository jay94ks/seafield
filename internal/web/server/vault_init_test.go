// SPDX-License-Identifier: Apache-2.0

package server

import (
	"testing"

	"github.com/jay94ks/seafield/internal/web/sfc"
)

// qa4: a tenant whose Vault tree does not exist yet gets a clear refusal
// on create, and its manager can create the tree from the web.
func TestFakeTenantVaultInit(t *testing.T) {
	f, _ := newFakeFixture(t)
	op := opSeq("7a017001")
	fakeLogin(t, f, "admin")
	if code, out := f.do("POST", "/api/v1/ops", map[string]any{"opId": op(), "action": sfc.ActionCreateTenant, "principal": "u-admin", "expected": 0, "payload": map[string]any{"ID": "qa4"}}); opState(t, code, out) != "applied" {
		t.Fatalf("tenant: %d %v", code, out)
	}
	base := "/api/v1/t/qa4/vault"
	if code, out := f.do("POST", base, map[string]any{"opId": op(), "parent": "qa4", "id": "value", "kind": "secret", "keys": []string{"value"}}); code != 409 || errCode(out) != "vault-not-initialized" {
		t.Fatalf("create before init: %d %v", code, out)
	}
	if code, out := f.do("POST", base+"/init", map[string]any{"opId": op()}); opState(t, code, out) != "applied" {
		t.Fatalf("init: %d %v", code, out)
	}
	if code, out := f.do("POST", base+"/init", map[string]any{"opId": op()}); code != 409 || errCode(out) != "exists" {
		t.Fatalf("init twice: %d %v", code, out)
	}
	if code, out := f.do("POST", base, map[string]any{"opId": op(), "parent": "qa4", "id": "db", "kind": "group"}); opState(t, code, out) != "applied" {
		t.Fatalf("create after init: %d %v", code, out)
	}
}
