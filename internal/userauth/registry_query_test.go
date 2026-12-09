// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"github.com/jay94ks/seafield/internal/userauth/api"
	"strings"
	"testing"
)

// The registry page queries name their tenant and carry nothing else; who may
// read them is checked on the actual wire in registry_wire_test.go.
func TestRegistryPageQueriesNameTheirTenant(t *testing.T) {
	for _, q := range []api.TenantPageQuery{{Tenant: "tenant"}, {Tenant: "tenant", After: "tenant/private"}} {
		if !q.Valid() {
			t.Fatal("valid page query rejected", q)
		}
	}
	for _, q := range []api.TenantPageQuery{{}, {After: "tenant/private"}, {Tenant: "../tenant"}, {Tenant: "tenant", After: strings.Repeat("a", 513)}} {
		if q.Valid() {
			t.Fatal("invalid page query accepted", q)
		}
	}
	for _, raw := range []string{`{"Tenant":"tenant","Node":"node-a"}`, `{"Tenant":"tenant","ImageResolve":{"Ref":"busybox"}}`} {
		if strict([]byte(raw), &api.TenantPageQuery{}) == nil {
			t.Fatal("foreign field accepted", raw)
		}
	}
	for _, q := range []api.RegistryCredentialQuery{{ID: "../private", Actions: []string{"pull"}}, {Tenant: "tenant", Actions: []string{"pull"}}, {Tenant: "tenant", ID: "private"}, {Tenant: "tenant", ID: "private", Actions: []string{"pull", "login"}}} {
		if q.Valid() {
			t.Fatal("invalid credential query accepted", q)
		}
	}
	if !(api.RegistryCredentialQuery{Tenant: "tenant", ID: "private", Repository: "team/app", Actions: []string{"pull", "push"}}).Valid() {
		t.Fatal("valid credential query rejected")
	}
	// Tenant "" names a cluster built-in registry, on the credential and the
	// registries page only; the other tenant pages still need a tenant.
	if !(api.RegistryCredentialQuery{ID: "shared", Actions: []string{"pull"}}).Valid() || !(api.RegistryPageQuery{}).Valid() || (api.RegistryPageQuery{Tenant: "../t"}).Valid() {
		t.Fatal("cluster registry queries")
	}
}

// The asked server signs a registry credential itself: the client trusts
// only servers it pinned, and the leader may not be one of them.
func TestRegistryCredentialIsSignedByTheAskedServer(t *testing.T) {
	rule := methodRules[api.RegistryCredentialMethod.Name]
	if !rule.local || rule.ingress {
		t.Fatal("registry-credential must be a local method served by workload servers", rule.local, rule.ingress)
	}
}
