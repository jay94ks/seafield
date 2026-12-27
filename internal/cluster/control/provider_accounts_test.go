// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/vps"
)

func providerCredential(t *testing.T, f *nodeStorageFixture, account string, c vps.Credential) *vps.SealedCredential {
	t.Helper()
	key, _ := vps.DeriveKey(bytes.Repeat([]byte{9}, 32), account)
	s, err := vps.Seal(f.p.Cluster, account, fmt.Sprintf("user-%d", f.next+1), c, key, f.node)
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
	key, _ := vps.DeriveKey(bytes.Repeat([]byte{9}, 32), "hs")
	bySomeone, _ := vps.Seal(f.p.Cluster, "hs", fmt.Sprintf("user-%d", f.next+1), token, key, f.manager)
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
	k, _ := vps.DeriveKey(bytes.Repeat([]byte{9}, 32), "le")
	if cred, err := vps.Open(a.Credential, k); err != nil || cred.AccountKey != acme.AccountKey || a.ACME.AccountURL == "" {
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

// A person's loan (§4.1) needs both the person's own right and the web's
// borrow key vouching for it; neither is enough alone.
func TestProviderKeyLoanNeedsThePersonAndTheCarrier(t *testing.T) {
	f := newNodeStorageFixture(t)
	borrow := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{77}, 32))
	borrowPub := [32]byte(borrow.Public().(ed25519.PublicKey))
	c, err := f.users.PutUser("admin", 0, access.User{ID: "auto", Username: "auto", Enabled: true, Credentials: []access.Credential{
		{ID: "web-borrow", Method: access.PrivateKey, PublicKey: borrowPub, Enabled: true, Operations: []string{BorrowProviderKeyOperation, "provider-accounts"}}}})
	if err != nil {
		t.Fatal(err)
	}
	writes, code := f.p.checkpoint(f.s, c)
	if code != state.Applied {
		t.Fatal(code)
	}
	f.checkpoint(CatalogKey, writes)
	const now = 500
	msg := []byte("the request bound to the session")
	proof := func(key ed25519.PrivateKey, at int64) *ProviderKeyCarrierProof {
		return &ProviderKeyCarrierProof{PublicKey: [32]byte(key.Public().(ed25519.PublicKey)), At: at, Message: msg, Signature: ed25519.Sign(key, msg), Window: 120}
	}
	loan := func(who, feature, purpose, tenant string, carrier *ProviderKeyCarrierProof) error {
		_, err := f.p.ProviderKeyLoanAllowed(f.s, f.sessions[who], now, feature, purpose, tenant, carrier)
		return err
	}
	got, err := f.p.ProviderKeyLoanAllowed(f.s, f.sessions["admin"], now, ProviderDNS, "dns-read", "", proof(borrow, now))
	if err != nil || got.CarrierUser != "auto" || got.CarrierCredential != "web-borrow" {
		t.Fatal("admin with the carrier", got, err)
	}
	if loan("admin", ProviderACME, "acme-order", "", proof(borrow, now-30)) != nil {
		t.Fatal("admin ACME with the carrier")
	}
	if loan("manager", ProviderDNS, "dns-change", "tenant", proof(borrow, now)) != nil || loan("manager", ProviderDNS, "dns-read", "tenant", proof(borrow, now)) != nil {
		t.Fatal("tenant manager DNS through its tenant")
	}
	for name, err := range map[string]error{
		"admin, no carrier":            loan("admin", ProviderDNS, "dns-read", "", nil),
		"tenant without a carrier":     loan("manager", ProviderDNS, "dns-read", "tenant", nil),
		"manager as an administrator":  loan("manager", ProviderDNS, "dns-read", "", proof(borrow, now)),
		"manager, ACME":                loan("manager", ProviderACME, "acme-order", "tenant", proof(borrow, now)),
		"manager, another tenant":      loan("manager", ProviderDNS, "dns-read", "other", proof(borrow, now)),
		"an unrestricted key vouching": loan("manager", ProviderDNS, "dns-read", "tenant", proof(f.admin, now)),
		"an old signature":             loan("admin", ProviderDNS, "dns-read", "", proof(borrow, now-600)),
		"another message":              loan("admin", ProviderDNS, "dns-read", "", &ProviderKeyCarrierProof{PublicKey: borrowPub, At: now, Message: []byte("other"), Signature: ed25519.Sign(borrow, msg), Window: 120}),
	} {
		if err == nil {
			t.Error(name, "was lent")
		}
	}
}
