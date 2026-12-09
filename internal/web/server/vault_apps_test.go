// SPDX-License-Identifier: Apache-2.0

package server

import (
	"strings"
	"testing"
)

// The app scope on the fake: the first create opens it, the list shows short
// names, and a purge is refused while the app uses the scope.
func TestAppSecretsFake(t *testing.T) {
	f, _ := newFakeFixture(t)
	fakeLogin(t, f, "alice")
	op := opSeq("a5ec0000")
	base := "/api/v1/t/shop/vault/apps/php-shop"
	if code, out := f.do("POST", base, map[string]any{"opId": op(), "name": "pw", "kind": "secret", "profile": "default", "keys": []string{"PW"}}); opState(t, code, out) != "applied" {
		t.Fatalf("create: %d %v", code, out)
	}
	code, v := f.do("GET", base, nil)
	items, _ := v["items"].([]any)
	if code != 200 || v["group"] != "a1--php-shop" || len(items) != 1 || items[0].(map[string]any)["name"] != "pw" || items[0].(map[string]any)["parentName"] != "" {
		t.Fatalf("list: %d %v", code, v)
	}
	if code, out := f.do("GET", "/api/v1/t/shop/vault/apps/Bad_App", nil); code != 422 {
		t.Fatalf("bad app: %d %v", code, out)
	}
	_, out := f.do("GET", "/api/v1/t/shop/apps/php-shop/source", nil)
	doc := strings.Replace(out["yaml"].(string), "      node: node-b\n", "      node: node-b\n      secrets: {from: [a1--php-shop--pw]}\n", 1)
	if code, out := f.do("POST", "/api/v1/t/shop/apps/deploy", map[string]any{"opId": op(), "yaml": doc}); opState(t, code, out) != "applied" {
		t.Fatalf("deploy: %d %v", code, out)
	}
	if code, out := f.do("POST", base+"/purge", map[string]any{"opId": op()}); code != 409 || errCode(out) != "in-use" {
		t.Fatalf("purge in use: %d %v", code, out)
	}
}
