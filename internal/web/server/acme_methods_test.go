// SPDX-License-Identifier: Apache-2.0

package server

import "testing"

// An administrator may choose HTTP-01 for a name under a connected DNS
// domain; a wildcard stays DNS-01, and {} goes back to automatic.
func TestACMEChosenMethods(t *testing.T) {
	f, _, _, _ := acmeFixture(t)
	f.srv.opt.ACMEHTTP01 = true
	acct := newAccount(t, f)
	if code, out := f.do("POST", "/api/v1/acme/certs", map[string]any{"name": "w", "names": []string{"*.example.com"}, "account": acct,
		"methods": map[string]string{"*.example.com": "http-01"}}); code != 422 || errCode(out) != "wildcard-needs-dns" {
		t.Fatalf("wildcard: %d %v", code, out)
	}
	if code, out := f.do("POST", "/api/v1/acme/certs", map[string]any{"name": "w", "names": []string{"shop.example.com"}, "account": acct,
		"methods": map[string]string{"other.example.com": "http-01"}}); code != 422 || errCode(out) != "invalid" {
		t.Fatalf("not a name: %d %v", code, out)
	}
	code, out := f.do("POST", "/api/v1/acme/certs", map[string]any{"name": "app", "names": []string{"shop.example.com", "*.example.com"}, "account": acct,
		"methods": map[string]string{"shop.example.com": "http-01"}})
	if code != 201 || out["certificate"].(map[string]any)["methods"].(map[string]any)["shop.example.com"] != "http-01" {
		t.Fatalf("add: %d %v", code, out)
	}
	_, out = f.do("GET", "/api/v1/acme/certs/app", nil)
	m, rs := out["methods"].(map[string]any), out["methodReasons"].(map[string]any)
	if m["*.example.com"] != "dns-01" || m["shop.example.com"] == "dns-01" || rs["shop.example.com"] != "no-responder" {
		t.Fatalf("methods: %v %v", m, rs)
	}
	code, out = f.do("PUT", "/api/v1/acme/certs/app", map[string]any{"autoRenew": true, "keyTypes": []string{"ec256"}, "methods": map[string]string{}})
	if code != 200 || out["certificate"].(map[string]any)["methods"] != nil {
		t.Fatalf("back to automatic: %d %v", code, out)
	}
	if _, out = f.do("GET", "/api/v1/acme/certs/app", nil); out["methods"].(map[string]any)["shop.example.com"] != "dns-01" {
		t.Fatalf("automatic: %v", out)
	}
}
