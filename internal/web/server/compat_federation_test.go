// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/web/sfc"
)

func testJWK(t *testing.T, kid string, private bool) string {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	k := map[string]string{"kty": "OKP", "crv": "Ed25519", "x": base64.RawURLEncoding.EncodeToString(pub)}
	if kid != "" {
		k["kid"] = kid
	}
	if private {
		k["d"] = base64.RawURLEncoding.EncodeToString(priv.Seed())
	}
	raw, _ := json.Marshal(k)
	return string(raw)
}

func federationRows(t *testing.T, f interface {
	do(string, string, any) (int, map[string]any)
}, path string) (map[string]any, []map[string]any) {
	t.Helper()
	code, out := f.do("GET", path, nil)
	if code != 200 {
		t.Fatalf("%s: %d %v", path, code, out)
	}
	var rows []map[string]any
	for _, c := range out["credentials"].([]any) {
		if c := c.(map[string]any); c["method"] == "compat-federation" {
			rows = append(rows, c)
		}
	}
	return out, rows
}

func TestFakeCompatFederation(t *testing.T) {
	f, _ := newFakeFixture(t)
	_, out := f.do("POST", "/api/v1/auth/credential/challenge", map[string]any{"username": "alice", "method": "password"})
	f.do("POST", "/api/v1/auth/credential/login", map[string]any{"ticketId": out["ticketId"], "secret": "alice"})
	path := "/api/v1/me/compat-federations"
	m, _ := federationRows(t, f, "/api/v1/me/credentials")
	rev := m["accountRevision"]
	sub := []map[string]any{{"name": "sub", "value": "repo:shop/web:", "prefix": true}}
	body := func(extra map[string]any) map[string]any {
		b := map[string]any{"opId": newOpID(), "expected": rev, "purposes": []string{"registry"}, "issuer": "https://ci.example", "audience": "sfc",
			"claims": sub, "keys": testJWK(t, "k1", false)}
		for k, v := range extra {
			b[k] = v
		}
		return b
	}
	for _, c := range []struct {
		extra map[string]any
		code  int
		err   string
	}{
		{map[string]any{"claims": []map[string]any{{"name": "repository", "value": "shop/web"}}}, 400, "bad-request"},
		{map[string]any{"claims": []map[string]any{{"name": "sub", "value": "repo:", "prefix": true}}}, 422, "sub-prefix"},
		{map[string]any{"keys": testJWK(t, "k1", true)}, 422, "invalid-jwk"},
		{map[string]any{"keys": testJWK(t, "", false)}, 422, "invalid-jwk"},
		{map[string]any{"keys": `{"keys":[` + testJWK(t, "a", false) + `]}`, "kid": "b"}, 400, "bad-request"},
		{map[string]any{"keys": "nope"}, 422, "invalid-jwk"},
		{map[string]any{"name": "Bad Name"}, 400, "bad-request"},
		{map[string]any{"expected": 999}, 409, "stale"},
	} {
		if code, out := f.do("POST", path, body(c.extra)); code != c.code || errCode(out) != c.err {
			t.Fatalf("%v: %d %v", c.extra, code, out)
		}
	}
	// a single JWK without kid takes the kid field; private members never pass
	code, out := f.do("POST", path, body(map[string]any{"keys": testJWK(t, "", false), "kid": "ci-1", "label": "CI"}))
	if opState(t, code, out) != "applied" || out["credential"] != "federation-1" {
		t.Fatalf("add: %d %v", code, out)
	}
	m, rows := federationRows(t, f, "/api/v1/me/credentials")
	fed, _ := rows[0]["federation"].(map[string]any)
	keys, _ := fed["keys"].([]any)
	if len(rows) != 1 || fed["issuer"] != "https://ci.example" || len(keys) != 1 || keys[0].(map[string]any)["kid"] != "ci-1" || keys[0].(map[string]any)["alg"] != "EdDSA" || rows[0]["tenants"] == nil {
		t.Fatalf("row: %v", rows)
	}
	// keys: add from a JWKS, remove the old one, at the rule's revision
	kpath := path + "/federation-1/keys"
	jwks := `{"keys":[` + testJWK(t, "ci-2", false) + `]}`
	if code, out := f.do("POST", kpath, map[string]any{"opId": newOpID(), "expected": 1, "add": jwks}); code != 409 {
		t.Fatalf("stale keys: %d %v", code, out)
	}
	code, out = f.do("POST", kpath, map[string]any{"opId": newOpID(), "expected": rows[0]["revision"], "add": jwks, "remove": []string{"ci-1"}})
	if opState(t, code, out) != "applied" {
		t.Fatalf("keys: %d %v", code, out)
	}
	_, rows = federationRows(t, f, "/api/v1/me/credentials")
	keys = rows[0]["federation"].(map[string]any)["keys"].([]any)
	if len(keys) != 1 || keys[0].(map[string]any)["kid"] != "ci-2" {
		t.Fatalf("after keys: %v", keys)
	}
	if code, _ := f.do("POST", path+"/nope/keys", map[string]any{"opId": newOpID(), "expected": 1, "remove": []string{"x"}}); code != 404 {
		t.Fatalf("unknown rule: %d", code)
	}
	// revoke as any compat credential
	m, _ = federationRows(t, f, "/api/v1/me/credentials")
	code, out = f.do("POST", "/api/v1/ops", map[string]any{"opId": newOpID(), "action": sfc.ActionDeleteCompatCredential, "principal": m["id"], "expected": m["accountRevision"],
		"payload": map[string]any{"User": m["id"], "Credential": "federation-1"}})
	if opState(t, code, out) != "applied" {
		t.Fatalf("delete: %d %v", code, out)
	}
}

// A real sfcd takes the rule and the key delta the web built.
func TestRealServerCompatFederation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	f, c := newRealFixture(t, ctx, 1)
	op := realOpID()
	if code, out := keyLogin(f, "admin", c.Admin.Private); code != 200 {
		t.Fatalf("admin login: %d %v", code, out)
	}
	me, _ := federationRows(t, f, "/api/v1/me/credentials")
	code, out := f.do("POST", "/api/v1/me/compat-federations", map[string]any{"opId": op(), "expected": me["accountRevision"], "name": "gha", "purposes": []string{"registry"}, "cluster": true,
		"issuer": "https://token.actions.githubusercontent.com", "audience": "sfc", "claims": []map[string]any{{"name": "sub", "value": "repo:shop/web:", "prefix": true}},
		"keys": testJWK(t, "k1", false), "maxAccessSeconds": 600})
	if opState(t, code, out) != "applied" || out["credential"] != "gha" {
		t.Fatalf("add: %d %v", code, out)
	}
	_, rows := federationRows(t, f, "/api/v1/me/credentials")
	if len(rows) != 1 || rows[0]["federation"].(map[string]any)["maxAccessSeconds"].(float64) != 600 {
		t.Fatalf("rows: %v", rows)
	}
	code, out = f.do("POST", "/api/v1/me/compat-federations/gha/keys", map[string]any{"opId": op(), "expected": rows[0]["revision"], "add": testJWK(t, "k2", false), "remove": []string{"k1"}})
	if opState(t, code, out) != "applied" {
		t.Fatalf("keys: %d %v", code, out)
	}
}
