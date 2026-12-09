// SPDX-License-Identifier: Apache-2.0

package server

import "testing"

// Issuing a wildcard again soon after: the CA still holds valid
// authorizations, gives the order no challenges, and the web writes no
// (empty) TXT set, which a provider refuses (lab: Hostinger 422).
func TestACMEReissueWithValidAuthorizations(t *testing.T) {
	f, _, ca, _ := acmeFixture(t)
	ca.ReuseAuthorizations = true
	acct := newAccount(t, f)
	if code, out := f.do("POST", "/api/v1/acme/certs", map[string]any{"name": "wild", "names": []string{"example.com", "*.example.com"}, "account": acct}); code != 201 {
		t.Fatalf("add cert: %d %v", code, out)
	}
	for i, op := range []string{opA, opB} {
		if code, out := f.do("POST", "/api/v1/acme/certs/wild/issue", map[string]any{"opId": op}); code != 202 {
			t.Fatalf("issue %d: %d %v", i, code, out)
		}
		o := lastOrder(waitCert(t, f, "wild"))
		if o["state"] != "done" {
			t.Fatalf("order %d: %v", i, o)
		}
		if i == 1 {
			for _, st := range o["steps"].([]any) {
				m := st.(map[string]any)
				if n := m["name"]; (n == "txt" || n == "propagation" || n == "cleanup") && m["state"] != "skipped" {
					t.Fatalf("reissue step %v: %v", n, m)
				}
			}
		}
	}
	if ca.Issued() != 2 {
		t.Fatalf("issued %d", ca.Issued())
	}
}
