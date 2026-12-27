// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/jay94ks/seafield/internal/web/dns"
	"github.com/jay94ks/seafield/internal/web/seal"
	"github.com/jay94ks/seafield/internal/web/sfc"
)

// A rolling update: one member without the carried loan keeps today's way,
// a cluster that cannot be asked is an error, not silently today's way.
func TestProviderKeyCarriedGate(t *testing.T) {
	f, _, _, fake := acmeFixture(t)
	const records = "/api/v1/dns/domains/example.com/records"
	old := sfc.FixtureServerVersion
	old.ClusterFeatures = nil
	fake.SetServerVersion(old)
	lent := fake.ProviderKeysLentFor("u-admin")
	if code, out := f.do("GET", records, nil); code != 200 || fake.ProviderKeysLentFor("u-admin") != lent {
		t.Fatalf("old member: %d %v, lent to the person %d", code, out, fake.ProviderKeysLentFor("u-admin")-lent)
	}
	fake.SetServerVersion(sfc.FixtureServerVersion)
	if code, out := f.do("GET", records, nil); code != 200 || fake.ProviderKeysLentFor("u-admin") != lent+1 {
		t.Fatalf("all new: %d %v, lent to the person %d", code, out, fake.ProviderKeysLentFor("u-admin")-lent)
	}
	fake.FailNext("server-version", sfc.CodeUnavailable)
	all := fake.ProviderKeysLent()
	if code, out := f.do("GET", records, nil); code == 200 || fake.ProviderKeysLent() != all {
		t.Fatalf("cluster not asked: %d %v", code, out)
	}
}

// A login whose allowed actions leave borrow-provider-key out is refused
// with its own code, and nothing is borrowed for it by the automation
// account.
func TestProviderKeyLoginNotAllowed(t *testing.T) {
	f, _, _, fake := acmeFixture(t)
	fake.ChangeUser("admin", func(u *sfc.User) { u.Operations = []string{"put-certificate"} })
	all := fake.ProviderKeysLent()
	code, out := f.do("GET", "/api/v1/dns/domains/example.com/records", nil)
	if code != 403 || errCode(out) != "borrow-not-allowed" || fake.ProviderKeysLent() != all {
		t.Fatalf("%d %v, lent %d", code, out, fake.ProviderKeysLent()-all)
	}
}

// worldTXT reads TXT values straight from the fake provider, without a
// borrowed key.
func worldTXT(t *testing.T, world *dns.FakeWorld, rel string) []string {
	t.Helper()
	z, err := dns.FakeVendor(world).New("fake-reader", dns.Env{}).GetZone(context.Background(), "example.com")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	if set := z.Find(dns.Key{Name: rel, Type: "TXT"}); set != nil {
		for _, r := range set.Records {
			out = append(out, r.Content)
		}
	}
	return out
}

type worldResolver struct {
	t     *testing.T
	world *dns.FakeWorld
	first func() // run at the first TXT query
	once  sync.Once
}

func (r *worldResolver) Query(_ context.Context, server, fqdn, rtype string, _ bool) (dns.Answer, error) {
	if rtype == "NS" {
		return dns.Answer{Values: []string{"ns1.fake-dns.test"}}, nil
	}
	if server != "ns1.fake-dns.test:53" {
		return dns.Answer{}, errors.New("unexpected query to " + server)
	}
	if r.first != nil {
		r.once.Do(r.first)
	}
	return dns.Answer{Values: worldTXT(r.t, r.world, strings.TrimSuffix(strings.TrimSuffix(fqdn, "."), ".example.com"))}, nil
}

func orderShop(t *testing.T, f *fixture, acct string) {
	t.Helper()
	if code, out := f.do("POST", "/api/v1/acme/certs", map[string]any{"name": "shop", "names": []string{"shop.example.com"}, "account": acct}); code != 201 {
		t.Fatalf("add cert: %d %v", code, out)
	}
	if code, out := f.do("POST", "/api/v1/acme/certs/shop/issue", map[string]any{"opId": opA}); code != 202 {
		t.Fatalf("issue: %d %v", code, out)
	}
}

// An administrator's order needs no right of the automation account beyond
// its own registration: the propagation looks read through the provider the
// order holds.
func TestACMEOrderByPersonWithoutAutomationRight(t *testing.T) {
	f, world, ca, fake := acmeFixture(t)
	acct := newAccount(t, f)
	fake.ChangeUser("sfc-borrow", func(u *sfc.User) { u.SystemAdmin = false })
	f.srv.opt.Resolver = &worldResolver{t: t, world: world}
	ca.Lookup = func(_ context.Context, fqdn string) ([]string, error) {
		return worldTXT(t, world, strings.TrimSuffix(strings.TrimSuffix(fqdn, "."), ".example.com")), nil
	}
	orderShop(t, f, acct)
	if out := waitCert(t, f, "shop"); lastOrder(out)["state"] != "done" {
		t.Fatalf("order: %v", lastOrder(out))
	}
}

// The person's login ends after the preflight: the TXT records are still
// removed.
func TestACMEOrderSessionEndsAfterPreflight(t *testing.T) {
	f, world, ca, fake := acmeFixture(t)
	acct := newAccount(t, f)
	wrote := false
	f.srv.opt.Resolver = &worldResolver{t: t, world: world, first: func() {
		wrote = len(worldTXT(t, world, "_acme-challenge.shop")) == 1
		f.do("POST", "/api/v1/auth/logout", nil)
	}}
	ca.Lookup = func(_ context.Context, fqdn string) ([]string, error) {
		return worldTXT(t, world, "_acme-challenge.shop"), nil
	}
	lent := fake.ProviderKeysLentFor("u-admin")
	orderShop(t, f, acct)
	f.srv.WaitOrders()
	if left := worldTXT(t, world, "_acme-challenge.shop"); !wrote || len(left) != 0 {
		t.Fatalf("wrote %v, TXT left %v", wrote, left)
	}
	if fake.ProviderKeysLentFor("u-admin") == lent {
		t.Fatal("the order did not borrow for the person")
	}
}

// A tenant manager sees and imports the provider's RRSets of the tenant's
// domain with the manager's own right.
func TestClusterRecordsImportByTenantManager(t *testing.T) {
	f, fake := newFakeFixture(t)
	world := dns.NewFakeWorld()
	box, _ := seal.Open(t.TempDir(), bytes.Repeat([]byte{3}, seal.KeySize))
	f.srv.opt.DNS, f.srv.opt.Seal = fakeDNSRegistry(world), box
	op := opSeq("d5e0c0ff")
	fakeLogin(t, f, "admin")
	code, out := f.do("POST", "/api/v1/cluster/ingress/tree/changes", map[string]any{"opId": op(), "ops": []map[string]any{{"op": "domain-add", "address": "example.com", "value": map[string]any{"owner": map[string]any{"kind": "tenant", "tenant": "shop"}}}}})
	if opState(t, code, out) != "applied" {
		t.Fatalf("domain: %d %v", code, out)
	}
	addExampleDomain(t, f)
	fakeLogin(t, f, "alice")
	const path = "/api/v1/dns/domains/example.com/cluster-records"
	lent := fake.ProviderKeysLentFor("u-alice")
	code, doc := f.do("GET", path, nil)
	if code != 200 || !strings.Contains(fmt.Sprint(doc["unmanaged"]), "name:www") || fake.ProviderKeysLentFor("u-alice") == lent {
		t.Fatalf("unmanaged: %d %v", code, doc)
	}
	code, out = f.do("POST", path+"/import", map[string]any{"opId": op(), "name": "@", "type": "MX"})
	if opState(t, code, out) != "applied" {
		t.Fatalf("import: %d %v", code, out)
	}
}
