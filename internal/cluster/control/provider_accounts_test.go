// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/membership"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/vps"
)

func providerCredential(t *testing.T, f *nodeStorageFixture, account string, c vps.Credential) *vps.SealedCredential {
	t.Helper()
	key, _ := vpsTestKey(bytes.Repeat([]byte{9}, 32), account)
	s, err := sealRemembered(f.p.Cluster, account, fmt.Sprintf("user-%d", f.next+1), c, key, f.node)
	if err != nil {
		t.Fatal(err)
	}
	return &s
}

func TestProviderAccountsFeaturesAndSealing(t *testing.T) {
	f := newNodeStorageFixture(t)
	token := vps.Credential{AccessKey: "TOKEN-0001"}
	put := func(expected uint64, q ProviderAccountPut, want state.Code) {
		t.Helper()
		f.apply("admin", PutProviderAccountAction, expected, q, want)
	}
	f.apply("manager", PutProviderAccountAction, 0, ProviderAccountPut{Name: "hs", Vendor: "hostinger", Features: []string{ProviderDNS}, Credential: providerCredential(t, f, "hs", token)}, state.Forbidden)
	// Only what the vendor offers, sorted, never managed and owned together.
	put(0, ProviderAccountPut{Name: "hs", Vendor: "hostinger", Features: []string{ProviderVPSManaged}, Credential: providerCredential(t, f, "hs", token)}, state.Invalid)
	put(0, ProviderAccountPut{Name: "hs", Vendor: "hostinger", Features: []string{ProviderVPSOwned, ProviderDNS}, Credential: providerCredential(t, f, "hs", token)}, state.Invalid)
	put(0, ProviderAccountPut{Name: "hs", Vendor: "hostinger", Features: nil, Credential: providerCredential(t, f, "hs", token)}, state.Invalid)
	put(0, ProviderAccountPut{Name: "hs", Vendor: "nope", Features: []string{ProviderDNS}, Credential: providerCredential(t, f, "hs", token)}, state.Invalid)
	put(0, ProviderAccountPut{Name: "hs", Vendor: "hostinger", Features: []string{ProviderDNS}}, state.NotMet) // a new account needs a key
	// A key sealed by a non-voter is refused.
	key, _ := vpsTestKey(bytes.Repeat([]byte{9}, 32), "hs")
	bySomeone, _ := sealRemembered(f.p.Cluster, "hs", fmt.Sprintf("user-%d", f.next+1), token, key, f.manager)
	put(0, ProviderAccountPut{Name: "hs", Vendor: "hostinger", Features: []string{ProviderDNS}, Credential: &bySomeone}, state.Forbidden)
	// ACME details only on an ACME account.
	put(0, ProviderAccountPut{Name: "hs", Vendor: "hostinger", Features: []string{ProviderDNS}, Credential: providerCredential(t, f, "hs", token), ACME: &ProviderACMEInfo{Email: "a@example.com"}}, state.Invalid)
	put(0, ProviderAccountPut{Name: "hs", Vendor: "hostinger", Features: []string{ProviderDNS, ProviderVPSOwned}, Credential: providerCredential(t, f, "hs", token), TokenExpires: 1_900_000_000}, state.Applied)

	// One token, both features: the DNS list and the owned VPS list see it.
	page, err := f.p.ProviderAccountsPage(f.s, f.sessions["admin"], 3, ProviderAccountsQuery{Feature: ProviderDNS})
	if err != nil || page.Revision != 1 || len(page.Accounts) != 1 || page.Accounts[0].KeyHint != "0001" || page.Accounts[0].TokenExpires != 1_900_000_000 {
		t.Fatal("dns accounts", page, err)
	}
	if raw, _ := json.Marshal(page); bytes.Contains(raw, []byte("Box")) || bytes.Contains(raw, []byte("TOKEN")) {
		t.Fatal("sealed key in the public page")
	}
	if page, _ := f.p.ProviderAccountsPage(f.s, f.sessions["admin"], 3, ProviderAccountsQuery{Feature: ProviderACME}); len(page.Accounts) != 0 {
		t.Fatal("feature filter", page)
	}
	if _, err := f.p.ProviderAccountsPage(f.s, f.sessions["manager"], 3, ProviderAccountsQuery{}); err == nil {
		t.Fatal("manager read provider accounts")
	}
	if owned, err := f.p.OwnedVPSPage(f.s, f.sessions["admin"], 3, OwnedVPSQuery{}); err != nil || len(owned.Accounts) != 1 || owned.AccountRevision != 1 {
		t.Fatal("owned VPS page", owned, err)
	}

	// An ACME account: no key ID, the voter's account key alone.
	acme := vps.Credential{AccountKey: strings.Repeat("ab", 40)}
	put(1, ProviderAccountPut{Name: "le", Vendor: "letsencrypt", Features: []string{ProviderACME}, Credential: providerCredential(t, f, "le", acme), ACME: &ProviderACMEInfo{Email: "ops@example.com", AccountURL: "https://acme.example/acct/1"}}, state.Invalid) // a new key is not registered yet
	put(1, ProviderAccountPut{Name: "le", Vendor: "letsencrypt", Features: []string{ProviderACME}, Credential: providerCredential(t, f, "le", acme), ACME: &ProviderACMEInfo{Email: "ops@example.com", AgreedAt: 5}}, state.Applied)
	put(2, ProviderAccountPut{Name: "le", Vendor: "letsencrypt", Features: []string{ProviderACME}, ACME: &ProviderACMEInfo{Email: "ops@example.com", AccountURL: "http://acme.example/acct/1", AgreedAt: 5}}, state.Invalid)
	put(2, ProviderAccountPut{Name: "le", Vendor: "letsencrypt", Features: []string{ProviderACME}, ACME: &ProviderACMEInfo{Email: "ops@example.com", AccountURL: "https://acme.example/acct/1", AgreedAt: 5}}, state.Applied)
	put(3, ProviderAccountPut{Name: "le", Vendor: "letsencrypt-staging", Features: []string{ProviderACME}}, state.NotMet) // the vendor never changes
	c, _ := f.p.ProviderAccounts(f.s)
	a, _ := c.Account("le")
	k, _ := vpsTestKey(bytes.Repeat([]byte{9}, 32), "le")
	if cred, err := openStored(a.Credential, k); err != nil || cred.AccountKey != acme.AccountKey || a.ACME.AccountURL == "" {
		t.Fatal("acme account", a, err)
	}
}

func TestProviderAccountsWebUsesGuardRemoval(t *testing.T) {
	f := newNodeStorageFixture(t)
	f.apply("admin", PutProviderAccountAction, 0, ProviderAccountPut{Name: "hs", Vendor: "hostinger", Features: []string{ProviderDNS, ProviderVPSOwned}, Credential: providerCredential(t, f, "hs", vps.Credential{AccessKey: "T"})}, state.Applied)
	use := ProviderUse{Account: "hs", Feature: ProviderDNS, Owner: "web", Ref: "dns/example.com"}
	f.apply("manager", MarkProviderUseAction, 1, use, state.Forbidden)
	bad := use
	bad.Feature = ProviderVPSOwned // sfcd's own uses are read from their books
	f.apply("admin", MarkProviderUseAction, 1, bad, state.Invalid)
	bad = use
	bad.Account = "nope"
	f.apply("admin", MarkProviderUseAction, 1, bad, state.NotMet)
	f.apply("admin", MarkProviderUseAction, 1, use, state.Applied)
	f.apply("admin", MarkProviderUseAction, 2, use, state.Applied) // marking again is a no-op
	c, _ := f.p.ProviderAccounts(f.s)
	if len(c.Uses) != 1 {
		t.Fatal("uses", c.Uses)
	}
	// The feature cannot be turned off, nor the account removed, while used.
	f.apply("admin", PutProviderAccountAction, 3, ProviderAccountPut{Name: "hs", Vendor: "hostinger", Features: []string{ProviderVPSOwned}}, state.NotMet)
	f.apply("admin", RemoveProviderAccountAction, 3, ProviderAccountSelection{Name: "hs"}, state.NotMet)
	// An owned server holds vps-owned the same way.
	f.apply("admin", AttachOwnedVPSAction, 0, OwnedVPSAttach{Name: "edge-1", Account: "hs", InstanceID: "101", Install: OwnedInstallManual, Port: 8010}, state.Applied)
	f.apply("admin", PutProviderAccountAction, 3, ProviderAccountPut{Name: "hs", Vendor: "hostinger", Features: []string{ProviderDNS}}, state.NotMet)
	f.apply("admin", UnmarkProviderUseAction, 3, use, state.Applied)
	f.apply("admin", UnmarkProviderUseAction, 4, use, state.Applied) // idempotent
	f.apply("admin", PutProviderAccountAction, 5, ProviderAccountPut{Name: "hs", Vendor: "hostinger", Features: []string{ProviderVPSOwned}}, state.Applied)
	f.apply("admin", RemoveProviderAccountAction, 6, ProviderAccountSelection{Name: "hs"}, state.NotMet)
	f.apply("admin", DetachOwnedVPSAction, 1, OwnedVPSSelection{Name: "edge-1"}, state.Applied)
	f.apply("admin", RemoveProviderAccountAction, 6, ProviderAccountSelection{Name: "hs"}, state.Applied)
	if c, _ := f.p.ProviderAccounts(f.s); len(c.Accounts) != 0 || c.Revision != 7 {
		t.Fatal("not removed", c)
	}
}

func TestProviderAccountsLimit(t *testing.T) {
	f := newNodeStorageFixture(t)
	for i := 0; i < MaxProviderAccounts; i++ {
		name := fmt.Sprintf("a%d", i)
		f.apply("admin", PutProviderAccountAction, uint64(i), ProviderAccountPut{Name: name, Vendor: "iwinv", Features: []string{ProviderVPSManaged}, Credential: providerCredential(t, f, name, vps.Credential{AccessKey: "K"})}, state.Applied)
	}
	f.apply("admin", PutProviderAccountAction, MaxProviderAccounts, ProviderAccountPut{Name: "extra", Vendor: "iwinv", Features: []string{ProviderVPSManaged}, Credential: providerCredential(t, f, "extra", vps.Credential{AccessKey: "K"})}, state.NotMet)
}

func TestProviderKeyBorrowNeedsAnExplicitCredential(t *testing.T) {
	f := newNodeStorageFixture(t)
	// The fixture's sessions have unrestricted credentials: never enough.
	if f.p.ProviderKeyAllowed(f.s, f.sessions["admin"], 3) == nil {
		t.Fatal("an unrestricted admin session may borrow")
	}
	if !ProviderBorrowable(ProviderDNS) || !ProviderBorrowable(ProviderACME) || ProviderBorrowable(ProviderVPSOwned) || ProviderBorrowable(ProviderVPSManaged) {
		t.Fatal("borrowable features")
	}
	if !ValidProviderPurpose(ProviderDNS, "dns-change") || ValidProviderPurpose(ProviderDNS, "acme-order") {
		t.Fatal("purposes")
	}
}

// Every vendor offering a VPS feature is the vps vendor of the matching
// ownership, so VPS code and the account table agree.
func TestProviderVendorsMatchVPSVendors(t *testing.T) {
	for _, vendor := range ProviderVendors() {
		features, _ := ProviderVendorFeatures(vendor)
		v, ok := vps.Lookup(vendor)
		switch {
		case slices.Contains(features, ProviderVPSManaged):
			if !ok || v.Ownership != vps.Managed {
				t.Error(vendor, "is not a managed vps vendor")
			}
		case slices.Contains(features, ProviderVPSOwned):
			if !ok || v.Ownership != vps.Owned {
				t.Error(vendor, "is not an owned vps vendor")
			}
		}
		if ProviderACMEVendor(vendor) && ok {
			t.Error(vendor, "is both an ACME CA and a VPS vendor")
		}
	}
}

// An account whose key a force removal accepted losing says so in the page, for
// the digest the mark was made for only.
func TestProviderAccountPageSaysTheKeyWasLost(t *testing.T) {
	f := newNodeStorageFixture(t)
	f.apply("admin", PutProviderAccountAction, 0, ProviderAccountPut{Name: "hs", Vendor: "hostinger", Features: []string{ProviderDNS}, Credential: providerCredential(t, f, "hs", vps.Credential{AccessKey: "TOKEN-0001"})}, state.Applied)
	read := func() ProviderPublicAccount {
		t.Helper()
		page, err := f.p.ProviderAccountsPage(f.s, f.sessions["admin"], 3, ProviderAccountsQuery{})
		if err != nil || len(page.Accounts) != 1 {
			t.Fatal(page, err)
		}
		return page.Accounts[0]
	}
	if read().KeyLost {
		t.Fatal("an account was lost before any removal")
	}
	accounts, err := f.p.ProviderAccounts(f.s)
	if err != nil || len(accounts.Accounts) != 1 {
		t.Fatal(accounts, err)
	}
	cred := accounts.Accounts[0].Credential
	mark := func(digest [32]byte) {
		t.Helper()
		d, err := f.p.Members(f.s)
		if err != nil {
			t.Fatal(err)
		}
		d.Revision++
		d.Lost = nil
		d = d.MarkLost([]membership.LostSecret{{Kind: HolderProvider, ID: hex.EncodeToString(cred.KeyID[:]), Digest: digest}})
		writes, code := f.p.memberCheckpoint(f.s, d)
		if code != state.Applied {
			t.Fatal(code)
		}
		if f.s, _, err = state.ApplyReduced(f.s, f.s.Index()+1, state.Command{Kind: state.Module, Actor: "anchor", Epoch: f.s.ModuleEpoch(), RequestID: fmt.Sprintf("mark-%d", d.Revision), Key: MembersKey, Expected: f.s.Object(MembersKey).Revision, Value: "fixture"}, nil, func(state.State, state.Command) (map[string][]byte, state.Code) { return writes, state.Applied }); err != nil {
			t.Fatal(err)
		}
	}
	mark([32]byte{7})
	if read().KeyLost {
		t.Fatal("a mark for another digest counted")
	}
	mark(cred.Digest)
	if !read().KeyLost {
		t.Fatal("the lost key was not shown")
	}
}
