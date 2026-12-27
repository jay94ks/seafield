// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/web/dns"
	"github.com/jay94ks/seafield/internal/web/seal"
)

// Token notices go out once at 14, 3 and 1 days to the person who connected
// the account, start over after a new token moves the expiry, and are
// forgotten for a removed account.
func TestProviderTokenNotices(t *testing.T) {
	f, _ := newFakeFixture(t)
	end := time.Unix(1_800_000_000, 0).Unix()
	accounts := []control.ProviderPublicAccount{{Name: "hsdns", Vendor: "hostinger", Features: []string{control.ProviderDNS}, TokenExpires: end, AddedBy: "u-admin"},
		{Name: "noexp", Vendor: "hostinger", AddedBy: "u-admin"}}
	count := func() int {
		_, n, err := f.store.ListNotifications("u-admin", false, 100)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	base := count()
	at := func(daysLeft float64) time.Time {
		return time.Unix(end, 0).Add(-time.Duration(daysLeft * float64(24*time.Hour)))
	}
	for _, d := range []float64{15, 13.5, 13, 2.5, 0.5, 0.2} {
		f.srv.providerWarn(at(d), accounts)
	}
	if got := count() - base; got != 3 {
		t.Fatalf("notices = %d, want 3", got)
	}
	ns, _, _ := f.store.ListNotifications("u-admin", false, 1)
	if ns[0].Kind != NotifyProviderToken || ns[0].Link != "/system/providers" || ns[0].Text.Args["account"] != "hsdns" {
		t.Fatalf("notice = %+v", ns[0])
	}
	accounts[0].TokenExpires = end + 90*24*3600
	f.srv.providerWarn(time.Unix(accounts[0].TokenExpires, 0).Add(-2*24*time.Hour), accounts)
	if got := count() - base; got != 4 {
		t.Fatalf("after a new token notices = %d, want 4", got)
	}
	f.srv.providerWarn(at(1), nil)
	if _, err := f.store.GetProviderTokenWarn("hsdns"); err == nil {
		t.Fatal("removed account kept its notice state")
	}
}

// A borrowed key lives at most ProviderKeyLifetime in memory: after that
// the next use borrows again.
func TestBorrowedKeyLifetime(t *testing.T) {
	f, fake := newFakeFixture(t)
	world := dns.NewFakeWorld()
	box, _ := seal.Open(t.TempDir(), bytes.Repeat([]byte{3}, seal.KeySize))
	f.srv.opt.DNS, f.srv.opt.Seal = fakeDNSRegistry(world), box
	clock := time.Now()
	f.srv.now = func() time.Time { return clock }
	fakeLogin(t, f, "admin")
	connectDNSAccount(t, f, "hsdns", "fake-token-1234")
	if code, out := f.do("POST", "/api/v1/dns/domains", map[string]any{"domain": "example.com", "provider": "hsdns"}); code != 201 {
		t.Fatalf("add domain: %d %v", code, out)
	}
	// Unattended work (here the TXT lookup of a propagation check) borrows
	// as the automation account and keeps the key; a person's request
	// never keeps one.
	unattended := func() {
		if _, err := f.srv.TXTLookup(context.Background(), "_acme-challenge.example.com"); err != nil {
			t.Fatalf("TXT lookup: %v", err)
		}
	}
	unattended()
	base := fake.ProviderKeysLent()
	unattended()
	if fake.ProviderKeysLent() != base {
		t.Fatalf("kept key borrowed again: %d", fake.ProviderKeysLent())
	}
	if code, _ := f.do("GET", "/api/v1/dns/domains/example.com/records", nil); code != 200 || fake.ProviderKeysLent() != base+1 {
		t.Fatalf("a person's request: %d lent=%d", code, fake.ProviderKeysLent())
	}
	if code, _ := f.do("GET", "/api/v1/dns/domains/example.com/records", nil); code != 200 || fake.ProviderKeysLent() != base+2 {
		t.Fatalf("a person's key kept: %d lent=%d", code, fake.ProviderKeysLent())
	}
	unattended()
	if fake.ProviderKeysLent() != base+2 {
		t.Fatalf("the automation key was dropped: %d", fake.ProviderKeysLent())
	}
	clock = clock.Add(11 * time.Minute)
	unattended()
	if fake.ProviderKeysLent() != base+3 {
		t.Fatalf("after the lifetime: lent=%d", fake.ProviderKeysLent())
	}
	// the account removed elsewhere (no web use left): the key is not used
	if code, _ := f.do("DELETE", "/api/v1/dns/domains/example.com/provider", nil); code != 200 {
		t.Fatal("detach")
	}
	if code, out := f.do("DELETE", "/api/v1/system/providers/hsdns", map[string]any{"opId": newOpID()}); opState(t, code, out) != "applied" {
		t.Fatalf("remove: %d %v", code, out)
	}
	if code, out := f.do("GET", "/api/v1/dns/providers/hsdns/domains", nil); code != 409 || errCode(out) != "provider-missing" || !strings.Contains(out["error"].(map[string]any)["message"].(string), "외부 공급자") {
		t.Fatalf("removed account: %d %v", code, out)
	}
}
