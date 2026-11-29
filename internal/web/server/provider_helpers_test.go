// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/hex"
	"testing"

	"github.com/jay94ks/seafield/internal/web/acme"
	"github.com/jay94ks/seafield/internal/web/dns"
	"github.com/jay94ks/seafield/internal/web/sfc"
)

// fakeDNSRegistry has the fake DNS adapter under the hostinger vendor ID:
// provider accounts name real vendors, and hostinger is the one with dns.
func fakeDNSRegistry(world *dns.FakeWorld) *dns.Registry {
	v := dns.FakeVendor(world)
	v.Info.ID = "hostinger"
	reg := &dns.Registry{}
	reg.Register(v)
	return reg
}

// stagingCA is the fake CA under the letsencrypt-staging vendor ID.
type stagingCA struct{ *acme.FakeCA }

func (c stagingCA) Info() acme.CAInfo {
	i := c.FakeCA.Info()
	i.ID = "letsencrypt-staging"
	return i
}

// borrowReady makes the web automation account sfc-borrow (a system
// administrator)
// with both of its keys registered: the borrow key with borrowOperations.
// The caller is logged in as the admin.
func borrowReady(t *testing.T, f *fixture) {
	t.Helper()
	code, out := f.do("PUT", "/api/v1/system/automation", map[string]any{"username": "sfc-borrow"})
	if code != 200 || out["borrowPublicKey"] == nil {
		t.Fatalf("automation keys: %d %v", code, out)
	}
	key := func(field string) (k [32]byte) {
		raw, _ := hex.DecodeString(out[field].(string))
		copy(k[:], raw)
		return k
	}
	code, out = f.do("POST", "/api/v1/ops", map[string]any{"opId": newOpID(), "action": sfc.ActionPutUser, "principal": "u-admin", "expected": 0,
		"payload": map[string]any{"ID": "u-sfc-borrow", "Username": "sfc-borrow", "Enabled": true, "SystemAdmin": true,
			"Credentials": []any{
				map[string]any{"ID": "web-1", "Method": string(sfc.MethodPrivateKey), "PublicKey": key("publicKey"), "Enabled": true},
				map[string]any{"ID": "web-borrow", "Method": string(sfc.MethodPrivateKey), "PublicKey": key("borrowPublicKey"), "Enabled": true, "Operations": borrowOperations()},
			}}})
	if opState(t, code, out) != "applied" {
		t.Fatalf("put-user: %d %v", code, out)
	}
}

// connectProvider connects a provider account as the logged-in admin.
func connectProvider(t *testing.T, f *fixture, body map[string]any) {
	t.Helper()
	body["opId"] = newOpID()
	if code, out := f.do("POST", "/api/v1/system/providers", body); code != 200 && code != 201 || opState(t, code, out) != "applied" {
		t.Fatalf("connect %v: %d %v", body["name"], code, out)
	}
}

// connectDNSAccount makes the borrow setup and connects provider account
// name (hostinger, dns) with token.
func connectDNSAccount(t *testing.T, f *fixture, name, token string) {
	t.Helper()
	if f.srv.automationRow() == nil {
		borrowReady(t, f)
	}
	connectProvider(t, f, map[string]any{"name": name, "vendor": "hostinger", "features": []string{"dns"}, "token": token})
}
