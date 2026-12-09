// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/identity"
)

// An app's own secret scope on sfcd: the first create opens apps and the
// scope Group, rows come back by short name, a reference is looked up app →
// tenant → cluster, and the purge empties the scope so the next object
// opens a new generation.
func TestRealServerAppSecrets(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	f, c := newRealFixture(t, ctx, 1)
	op := realOpID()
	alice, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	c.Change(0, "shop", "create-tenant", 0, control.TenantID{ID: "shop"})
	c.Change(0, "alice", "put-user", 0, access.User{ID: "u-alice", Username: "alice", Enabled: true, Credentials: []access.Credential{{ID: "key", Method: access.PrivateKey, PublicKey: alice.Public, Enabled: true}}})
	c.Change(0, "alice-shop", "set-membership", 0, access.Membership{Tenant: "shop", User: "u-alice", Role: access.Manager, Enabled: true})
	c.Change(0, "shop-vault", "vault-init", 0, control.VaultRealm{Realm: "shop", Root: "shop"})
	realVaultProfiles(t, c, "shop")
	if code, out := keyLogin(f, "alice", alice.Private); code != 200 {
		t.Fatalf("alice login: %d %v", code, out)
	}
	step := func(method, path string, body map[string]any) map[string]any {
		t.Helper()
		code, out := f.do(method, path, body)
		if s := opState(t, code, out); s != "applied" {
			t.Fatalf("%s %s %v: %s %d %v", method, path, body, s, code, out)
		}
		return out
	}
	base := "/api/v1/t/shop/vault/apps/web"
	get := func() map[string]any {
		t.Helper()
		code, out := f.do("GET", base, nil)
		if code != 200 {
			t.Fatalf("list: %d %v", code, out)
		}
		return out
	}

	if v := get(); v["generation"] != float64(1) || v["group"] != "" || len(v["items"].([]any)) != 0 {
		t.Fatalf("no scope yet: %v", v)
	}
	step("POST", base, map[string]any{"opId": op(), "name": "db", "kind": "group"})
	step("POST", base, map[string]any{"opId": op(), "name": "password", "kind": "secret", "parent": "db", "profile": "values", "object": "shop/web-password", "keys": []string{"PASSWORD"}})
	v := get()
	items := v["items"].([]any)
	if v["group"] != "a1--web" || v["status"] != "active" || len(items) != 2 {
		t.Fatalf("scope: %v", v)
	}
	pw := items[1].(map[string]any)
	if pw["name"] != "password" || pw["parentName"] != "db" || pw["id"] != "a1--web--password" || pw["kind"] != "object" {
		t.Fatalf("secret row: %v", items)
	}
	// reserved and malformed names are refused before signing; an
	// app-scope ID outside its scope Group is refused by sfcd
	if code, out := f.do("POST", base, map[string]any{"opId": op(), "name": "app", "kind": "group"}); code != 422 {
		t.Fatalf("reserved: %d %v", code, out)
	}
	if code, out := f.do("POST", base, map[string]any{"opId": op(), "name": "x", "kind": "group", "parent": "nope--x"}); code != 422 {
		t.Fatalf("bad parent: %d %v", code, out)
	}
	code, out := f.do("POST", "/api/v1/t/shop/vault", map[string]any{"opId": op(), "parent": "shop", "id": "a1--web--x", "kind": "group"})
	if opState(t, code, out) == "applied" || out["op"].(map[string]any)["errorCode"] != "SECRET_APP_SCOPE" {
		t.Fatalf("app-shaped tenant id: %d %v", code, out)
	}

	// lookup order: app, then tenant; a tenant manager does not read the
	// cluster tree
	step("POST", "/api/v1/t/shop/vault", map[string]any{"opId": op(), "parent": "shop", "id": "token", "kind": "secret", "profile": "values", "object": "shop/token", "keys": []string{"T"}})
	resolve := func(q string) map[string]any {
		t.Helper()
		code, out := f.do("GET", base+"/resolve?"+q, nil)
		if code != 200 {
			t.Fatalf("resolve %s: %d %v", q, code, out)
		}
		return out
	}
	// an app secret named like a tenant one hides it from the app
	step("POST", base, map[string]any{"opId": op(), "name": "token", "kind": "secret", "profile": "values", "object": "shop/web-token", "keys": []string{"T"}})
	for _, it := range get()["items"].([]any) {
		if m := it.(map[string]any); fmt.Sprint(m["shadows"]) != map[bool]string{true: "[tenant]", false: "[]"}[m["name"] == "token"] {
			t.Fatalf("shadows: %v", m)
		}
	}
	if r := resolve("secret=password"); r["chosen"] != "app" || r["code"] != "" {
		t.Fatalf("app secret: %v", r)
	}
	r := resolve("secret=token")
	steps := r["steps"].([]any)
	if r["chosen"] != "app" || steps[0].(map[string]any)["found"] != true || steps[1].(map[string]any)["found"] != true || steps[2].(map[string]any)["readable"] != false {
		t.Fatalf("tenant secret: %v", r)
	}
	step("POST", "/api/v1/t/shop/vault", map[string]any{"opId": op(), "parent": "shop", "id": "shared", "kind": "secret", "profile": "values", "object": "shop/shared", "keys": []string{"S"}})
	if r := resolve("secret=shared"); r["chosen"] != "tenant" || r["steps"].([]any)[0].(map[string]any)["found"] != false {
		t.Fatalf("tenant only: %v", r)
	}
	if r := resolve("group=db"); r["chosen"] != "app" {
		t.Fatalf("app group: %v", r)
	}
	if r := resolve("secret=db"); r["chosen"] != "" || r["code"] != "SECRET_NOT_FOUND" {
		t.Fatalf("other kind: %v", r)
	}
	if r := resolve("secret=missing"); r["code"] != "SECRET_NOT_FOUND" {
		t.Fatalf("missing: %v", r)
	}
	if r := resolve("secret=a1--web--password"); r["code"] != "SECRET_APP_SCOPE" && r["code"] != "SECRET_NOT_FOUND" {
		t.Fatalf("direct id: %v", r)
	}

	// the purge revokes and retires the whole scope, leaves first
	po := op()
	out = step("POST", base+"/purge", map[string]any{"opId": po})
	if out["op"].(map[string]any)["action"] != "app-secrets-purge" {
		t.Fatalf("purge: %v", out)
	}
	if v := get(); v["group"] != "" || v["generation"] != float64(2) || len(v["items"].([]any)) != 0 {
		t.Fatalf("after purge: %v", v)
	}
	// the same opId again reads the job back
	step("POST", base+"/purge", map[string]any{"opId": po})
	// without a scope the purge does nothing and succeeds
	step("POST", base+"/purge", map[string]any{"opId": op()})
	if code, out := f.do("POST", "/api/v1/ops/"+po+"/resume", nil); code != 409 {
		t.Fatalf("resume job: %d %v", code, out)
	}
	step("POST", base, map[string]any{"opId": op(), "name": "db", "kind": "group"})
	if v := get(); v["group"] != "a2--web" || v["items"].([]any)[0].(map[string]any)["id"] != "a2--web--db" {
		t.Fatalf("new generation: %v", v)
	}
}
