// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/vps"
)

// ProviderAccountsKey holds the cluster's external provider accounts
// (devel/design/provider-accounts.md §2): Hostinger, iwinv, ACME CAs. Each
// account's key is sealed once here; VPS work opens it on a voter and the
// web borrows the DNS and ACME keys (provider-key, §4).
const ProviderAccountsKey = "control/provider-accounts"

// MaxProviderAccounts bounds the account list (§2).
const MaxProviderAccounts = 32

const maxProviderUses = 512

// Provider account features.
const (
	ProviderDNS        = "dns"
	ProviderVPSManaged = "vps-managed"
	ProviderVPSOwned   = "vps-owned"
	ProviderACME       = "acme"
)

// providerVendors is what each vendor can do. A combination not here is
// refused; a managed and an owned VPS feature never share an account.
var providerVendors = map[string][]string{
	"hostinger":           {ProviderDNS, ProviderVPSOwned},
	"iwinv":               {ProviderVPSManaged},
	"letsencrypt":         {ProviderACME},
	"letsencrypt-staging": {ProviderACME},
}

// ProviderVendorFeatures returns the features vendor offers, sorted; ok is
// false for an unknown vendor.
func ProviderVendorFeatures(vendor string) ([]string, bool) {
	f, ok := providerVendors[vendor]
	if !ok {
		return nil, false
	}
	out := slices.Clone(f)
	slices.Sort(out)
	return out, true
}

// ProviderVendors lists the known vendors, sorted.
func ProviderVendors() []string {
	out := make([]string, 0, len(providerVendors))
	for v := range providerVendors {
		out = append(out, v)
	}
	slices.Sort(out)
	return out
}

// ProviderACMEVendor reports whether vendor is an ACME CA: its sealed key
// is an account key the sealing voter makes, plus optional EAB.
func ProviderACMEVendor(vendor string) bool {
	return slices.Contains(providerVendors[vendor], ProviderACME)
}

// ProviderBorrowable reports whether feature's key may be lent to the web
// (§4). VPS keys stay with sfcd.
func ProviderBorrowable(feature string) bool {
	return feature == ProviderDNS || feature == ProviderACME
}

// ProviderPurposes are the borrow purposes of each borrowable feature.
var providerPurposes = map[string][]string{
	ProviderDNS:  {"dns-change", "dns-read"},
	ProviderACME: {"acme-order", "acme-register"},
}

// ValidProviderPurpose reports whether purpose is a borrow purpose of feature.
func ValidProviderPurpose(feature, purpose string) bool {
	return slices.Contains(providerPurposes[feature], purpose)
}

// ProviderAccount is one external provider account.
type ProviderAccount struct {
	Name     string
	Vendor   string
	Features []string // sorted, no duplicates, from providerVendors[Vendor]
	// Credential is sealed with a key only current voters derive.
	Credential vps.SealedCredential
	// TokenExpires is when the provider's token stops working, as the
	// operator entered it (0 = not known). The web sends the notices.
	TokenExpires int64             `json:",omitempty"`
	ACME         *ProviderACMEInfo `json:",omitempty"`
	AddedBy      string
	AddedAt      int64
	UpdatedBy    string
	UpdatedAt    int64
}

// ProviderACMEInfo is an ACME account's public part. AccountURL is "" until
// the web registers the sealed account key with the CA.
type ProviderACMEInfo struct {
	Email      string `json:",omitempty"`
	AccountURL string `json:",omitempty"`
	EAB        bool   `json:",omitempty"`
	AgreedAt   int64  `json:",omitempty"` // the user agreed to the CA's terms
}

// ProviderUse marks that the web uses an account's feature (a DNS domain,
// a certificate definition), so removing it or turning the feature off is
// refused. sfcd's own uses (VPS servers) are read from their books.
type ProviderUse struct {
	Account, Feature, Owner, Ref string
}

// ProviderAccountsCatalog is the checkpoint under ProviderAccountsKey.
type ProviderAccountsCatalog struct {
	Schema   uint8
	Cluster  [32]byte
	Revision uint64
	Accounts []ProviderAccount
	Uses     []ProviderUse `json:",omitempty"`
}

// ProviderAccountPut is put-provider-account's payload. A new account needs
// Credential; an existing one keeps its key when Credential is nil.
// Features, TokenExpires and ACME are replaced on every put.
type ProviderAccountPut struct {
	Name         string
	Vendor       string
	Features     []string
	Credential   *vps.SealedCredential `json:",omitempty"`
	TokenExpires int64                 `json:",omitempty"`
	ACME         *ProviderACMEInfo     `json:",omitempty"`
}

// ProviderAccountSelection is remove-provider-account's payload.
type ProviderAccountSelection struct{ Name string }

// Provider account actions.
const (
	PutProviderAccountAction    = "put-provider-account"
	RemoveProviderAccountAction = "remove-provider-account"
	MarkProviderUseAction       = "mark-provider-use"
	UnmarkProviderUseAction     = "unmark-provider-use"
	// BorrowProviderKeyOperation is the permission to borrow a DNS or ACME
	// key. A credential needs it listed explicitly (§4).
	BorrowProviderKeyOperation = "borrow-provider-key"
)

// ProviderAccountsQuery is the provider-accounts read; Feature narrows the
// list to accounts with that feature on.
type ProviderAccountsQuery struct {
	Feature string `json:",omitempty"`
}

// Valid reports whether q is well formed.
func (q ProviderAccountsQuery) Valid() bool {
	return q.Feature == "" || validProviderFeature(q.Feature)
}

// ProviderPublicAccount is an account as reads show it: no ciphertext.
type ProviderPublicAccount struct {
	Name         string
	Vendor       string
	Features     []string
	KeyHint      string            // last four characters of the token or access key
	SSHPublic    string            `json:",omitempty"`
	TokenExpires int64             `json:",omitempty"`
	ACME         *ProviderACMEInfo `json:",omitempty"`
	Uses         []ProviderUse     `json:",omitempty"` // the web's marks on it
	AddedBy      string
	AddedAt      int64
	UpdatedBy    string
	UpdatedAt    int64
}

// ProviderAccountsPage is the provider-accounts read.
type ProviderAccountsPage struct {
	Revision uint64
	Accounts []ProviderPublicAccount
}

// Public is a's read view, with the web's marks of uses.
func (a ProviderAccount) Public(uses []ProviderUse) ProviderPublicAccount {
	out := ProviderPublicAccount{Name: a.Name, Vendor: a.Vendor, Features: slices.Clone(a.Features), KeyHint: a.Credential.Hint, SSHPublic: a.Credential.SSHPublic, TokenExpires: a.TokenExpires,
		AddedBy: a.AddedBy, AddedAt: a.AddedAt, UpdatedBy: a.UpdatedBy, UpdatedAt: a.UpdatedAt}
	if a.ACME != nil {
		v := *a.ACME
		out.ACME = &v
	}
	for _, u := range uses {
		if u.Account == a.Name {
			out.Uses = append(out.Uses, u)
		}
	}
	return out
}

// Has reports whether a has feature on.
func (a ProviderAccount) Has(feature string) bool { return slices.Contains(a.Features, feature) }

func validProviderFeature(f string) bool {
	return f == ProviderDNS || f == ProviderVPSManaged || f == ProviderVPSOwned || f == ProviderACME
}

// ValidProviderFeatures reports whether fs (sorted, no duplicates) are
// features vendor offers, without a managed and an owned VPS feature together.
func ValidProviderFeatures(vendor string, fs []string) bool {
	allowed, ok := providerVendors[vendor]
	if !ok || len(fs) == 0 || len(fs) > len(allowed) {
		return false
	}
	for i, f := range fs {
		if !slices.Contains(allowed, f) || i > 0 && fs[i-1] >= f {
			return false
		}
	}
	return !(slices.Contains(fs, ProviderVPSManaged) && slices.Contains(fs, ProviderVPSOwned))
}

func providerText(s string, max int) bool {
	return len(s) <= max && utf8.ValidString(s) && !strings.ContainsAny(s, "\x00\r\n")
}

func (a *ProviderACMEInfo) valid() bool {
	return a == nil || providerText(a.Email, 254) && providerText(a.AccountURL, 512) && (a.AccountURL == "" || strings.HasPrefix(a.AccountURL, "https://")) && a.AgreedAt >= 0
}

func (u ProviderUse) valid() bool {
	return vps.ValidAccountName(u.Account) && ProviderBorrowable(u.Feature) && u.Owner == "web" && u.Ref != "" && providerText(u.Ref, 128)
}

func compareProviderUse(x, y ProviderUse) int {
	return strings.Compare(x.Account+"\x00"+x.Feature+"\x00"+x.Owner+"\x00"+x.Ref, y.Account+"\x00"+y.Feature+"\x00"+y.Owner+"\x00"+y.Ref)
}

func (a ProviderAccount) valid(cluster [32]byte) bool {
	acme := ProviderACMEVendor(a.Vendor)
	return vps.ValidAccountName(a.Name) && ValidProviderFeatures(a.Vendor, a.Features) && a.Credential.Validate() == nil && a.Credential.Cluster == cluster && a.Credential.Account == a.Name &&
		(a.ACME == nil || acme) && a.ACME.valid() && a.TokenExpires >= 0 &&
		validVPSUser(a.AddedBy) && validVPSUser(a.UpdatedBy) && a.AddedAt > 0 && a.UpdatedAt >= a.AddedAt
}

func (c ProviderAccountsCatalog) validate(cluster [32]byte) error {
	if c.Schema != 1 || c.Cluster != cluster || c.Revision == 0 || len(c.Accounts) > MaxProviderAccounts || len(c.Uses) > maxProviderUses {
		return ErrCatalog
	}
	last := ""
	for _, a := range c.Accounts {
		if !a.valid(cluster) || a.Name <= last {
			return ErrCatalog
		}
		last = a.Name
	}
	for i, u := range c.Uses {
		a, ok := c.Account(u.Account)
		if !u.valid() || !ok || !a.Has(u.Feature) || i > 0 && compareProviderUse(c.Uses[i-1], u) >= 0 {
			return ErrCatalog
		}
	}
	return nil
}

// ProviderAccounts reads the account catalog (empty before the first write).
func (p Policy) ProviderAccounts(s state.State) (ProviderAccountsCatalog, error) {
	c := ProviderAccountsCatalog{Schema: 1, Cluster: p.Cluster}
	raw, revision, err := readCheckpoint(s, ProviderAccountsKey, p.Cluster, p.TrustRoot)
	if err != nil {
		return c, err
	}
	if raw == nil {
		return c, nil
	}
	if canonical(raw, &c) != nil || c.Revision != revision || c.validate(p.Cluster) != nil {
		return c, ErrCatalog
	}
	return c, nil
}

// Account returns the account named name.
func (c ProviderAccountsCatalog) Account(name string) (ProviderAccount, bool) {
	i := slices.IndexFunc(c.Accounts, func(a ProviderAccount) bool { return a.Name == name })
	if i < 0 {
		return ProviderAccount{}, false
	}
	return c.Accounts[i], true
}

// ProviderAccountsAllowed: provider accounts are system administration.
func (p Policy) ProviderAccountsAllowed(s state.State, session access.Session, at int64, action string) error {
	return p.CertificateAllowed(s, session, at, action)
}

// ProviderAccountsPage reads the account list for a system administrator.
func (p Policy) ProviderAccountsPage(s state.State, session access.Session, at int64, q ProviderAccountsQuery) (ProviderAccountsPage, error) {
	if !q.Valid() {
		return ProviderAccountsPage{}, access.ErrInvalid
	}
	if p.ProviderAccountsAllowed(s, session, at, "provider-accounts") != nil {
		return ProviderAccountsPage{}, access.ErrDenied
	}
	c, err := p.ProviderAccounts(s)
	if err != nil {
		return ProviderAccountsPage{}, err
	}
	out := ProviderAccountsPage{Revision: c.Revision, Accounts: []ProviderPublicAccount{}}
	for _, a := range c.Accounts {
		if q.Feature == "" || a.Has(q.Feature) {
			out.Accounts = append(out.Accounts, a.Public(c.Uses))
		}
	}
	return out, nil
}

// ProviderKeyAllowed is the borrow check (§4): system administration and
// borrow-provider-key listed by name on the session's credential, so an
// unrestricted login or an sfcli session can never take a key out.
func (p Policy) ProviderKeyAllowed(s state.State, session access.Session, at int64) error {
	if p.CertificateAllowed(s, session, at, BorrowProviderKeyOperation) != nil {
		return access.ErrDenied
	}
	users, err := p.Catalog(s)
	if err != nil {
		return err
	}
	return users.ExplicitOperation(session, BorrowProviderKeyOperation)
}

// ProviderKeyCarrierProof is a carrier's signature over a loan request:
// Message is what the carrier signed at At (unix seconds).
type ProviderKeyCarrierProof struct {
	PublicKey          [32]byte
	At                 int64
	Message, Signature []byte
	// Window is how old At may be (seconds).
	Window int64
}

// ProviderKeyLoan is who a loan is for, as ProviderKeyLoanAllowed found it.
type ProviderKeyLoan struct {
	// CarrierUser and CarrierCredential name the borrow key that vouched
	// for a person's loan (empty when the session borrowed for itself).
	CarrierUser, CarrierCredential string
}

// ProviderKeyLoanAllowed is the borrow check of a request (§4, §4.1).
//
// Without a carrier the session borrows for itself (ProviderKeyAllowed).
// With one, the session is the person who asked and both must hold:
//   - the person's own right: a system administrator for every purpose,
//     otherwise a member of tenant (dns-read) or its manager (dns-change),
//     and the session's credential ceiling allows borrow-provider-key;
//   - the carrier: an enabled private-key credential listing
//     borrow-provider-key by name signed the request bound to this session,
//     at most Window seconds ago.
//
// So neither a person's session (sfcli, a stolen browser login) nor the
// borrow key alone takes a key out.
func (p Policy) ProviderKeyLoanAllowed(s state.State, session access.Session, at int64, feature, purpose, tenant string, carrier *ProviderKeyCarrierProof) (ProviderKeyLoan, error) {
	if carrier == nil {
		if tenant != "" {
			return ProviderKeyLoan{}, access.ErrDenied
		}
		return ProviderKeyLoan{}, p.ProviderKeyAllowed(s, session, at)
	}
	cur, err := p.Current(s)
	if err != nil {
		return ProviderKeyLoan{}, err
	}
	users, err := cur.Catalog(s)
	if err != nil {
		return ProviderKeyLoan{}, err
	}
	// A person's key login may carry an approval key: OperationAllowed
	// below holds it to that key's ceiling.
	if !access.RecentWithin(carrier.At, at, carrier.Window, access.ClockSkew()) {
		return ProviderKeyLoan{}, access.ErrDenied
	}
	user, credential, ok := users.ProviderKeyCarrier(carrier.PublicKey, BorrowProviderKeyOperation)
	if !ok || user == session.User && credential == session.Credential || !ed25519.Verify(carrier.PublicKey[:], carrier.Message, carrier.Signature) {
		return ProviderKeyLoan{}, access.ErrDenied
	}
	if tenant == "" {
		if cur.CertificateAllowed(s, session, at, BorrowProviderKeyOperation) != nil {
			return ProviderKeyLoan{}, access.ErrDenied
		}
		return ProviderKeyLoan{CarrierUser: user, CarrierCredential: credential}, nil
	}
	if feature != ProviderDNS || users.VerifySession(session, cur.Cluster, cur.Issuer(session.Issuer), at) != nil || users.OperationAllowed(session, BorrowProviderKeyOperation) != nil {
		return ProviderKeyLoan{}, access.ErrDenied
	}
	role, ok := users.TenantRole(session.User, tenant)
	if !ok || purpose != "dns-read" && role != access.Manager {
		return ProviderKeyLoan{}, access.ErrDenied
	}
	return ProviderKeyLoan{CarrierUser: user, CarrierCredential: credential}, nil
}

// providerFeatureInUse reports whether sfcd or the web still uses feature
// of account.
func (p Policy) providerFeatureInUse(s state.State, c ProviderAccountsCatalog, account, feature string) (bool, error) {
	switch feature {
	case ProviderVPSManaged:
		v, err := p.VPS(s)
		if err != nil {
			return false, err
		}
		return slices.ContainsFunc(v.Servers, func(x VPSServer) bool { return x.Account == account }), nil
	case ProviderVPSOwned:
		o, err := p.OwnedVPS(s)
		if err != nil {
			return false, err
		}
		return slices.ContainsFunc(o.Servers, func(x OwnedVPS) bool { return x.Account == account }), nil
	}
	return slices.ContainsFunc(c.Uses, func(u ProviderUse) bool { return u.Account == account && u.Feature == feature }), nil
}

func (p Policy) reduceProviderAccounts(s state.State, cmd state.Command) (map[string][]byte, state.Code) {
	if cmd.Key != ProviderAccountsKey || cmd.Kind != state.Module {
		return nil, state.Forbidden
	}
	p, err := p.Current(s)
	if err != nil {
		return nil, state.Invalid
	}
	users, err := p.Catalog(s)
	if err != nil {
		return nil, state.Invalid
	}
	op, err := p.Operation(users, cmd, false)
	if err != nil || p.authorizeCertificate(users, op) != nil {
		return nil, state.Forbidden
	}
	c, err := p.ProviderAccounts(s)
	if err != nil {
		return nil, state.Invalid
	}
	if op.Change.Expected != c.Revision {
		return nil, state.ConditionFailed
	}
	switch op.Change.Action {
	case PutProviderAccountAction:
		var q ProviderAccountPut
		if canonical(op.Change.Payload, &q) != nil || !vps.ValidAccountName(q.Name) || !ValidProviderFeatures(q.Vendor, q.Features) || q.TokenExpires < 0 || !q.ACME.valid() || q.ACME != nil && !ProviderACMEVendor(q.Vendor) {
			return nil, state.Invalid
		}
		old, exists := c.Account(q.Name)
		if exists && old.Vendor != q.Vendor {
			return state.Refuse("the account exists with another vendor")
		}
		a := old
		if !exists {
			if q.Credential == nil || len(c.Accounts) >= MaxProviderAccounts {
				return state.Refuse(providerAddBlocker(q.Credential == nil))
			}
			a = ProviderAccount{Name: q.Name, Vendor: q.Vendor, AddedBy: op.Session.User, AddedAt: op.At}
		}
		// Turning a feature off is refused while something uses it.
		for _, f := range old.Features {
			if slices.Contains(q.Features, f) {
				continue
			}
			used, err := p.providerFeatureInUse(s, c, q.Name, f)
			if err != nil {
				return nil, state.Invalid
			}
			if used {
				return state.Refuse("a feature being turned off is still in use: " + string(f))
			}
		}
		if q.Credential != nil {
			cred := *q.Credential
			if cred.Validate() != nil || cred.Cluster != p.Cluster || cred.Account != q.Name || cred.Request != op.RequestID {
				return nil, state.Invalid
			}
			// Only a current voter can derive the key, so only one may seal.
			members, err := p.Members(s)
			if err != nil || !members.VoterKey(cred.Sealer) {
				return nil, state.Forbidden
			}
			// A new ACME key is not registered with the CA yet.
			if q.ACME != nil && q.ACME.AccountURL != "" {
				return nil, state.Invalid
			}
			a.Credential = cred
		}
		a.Features, a.TokenExpires, a.ACME, a.UpdatedBy, a.UpdatedAt = slices.Clone(q.Features), q.TokenExpires, q.ACME, op.Session.User, op.At
		if a.UpdatedAt < a.AddedAt {
			return nil, state.Invalid
		}
		c.Accounts = slices.DeleteFunc(c.Accounts, func(x ProviderAccount) bool { return x.Name == q.Name })
		c.Accounts = append(c.Accounts, a)
		slices.SortFunc(c.Accounts, func(x, y ProviderAccount) int { return strings.Compare(x.Name, y.Name) })
	case RemoveProviderAccountAction:
		var q ProviderAccountSelection
		if canonical(op.Change.Payload, &q) != nil || !vps.ValidAccountName(q.Name) {
			return nil, state.Invalid
		}
		a, exists := c.Account(q.Name)
		if !exists {
			return state.Refuse("no provider account of that name")
		}
		for _, f := range a.Features {
			used, err := p.providerFeatureInUse(s, c, q.Name, f)
			if err != nil {
				return nil, state.Invalid
			}
			if used {
				return state.Refuse("the account's feature is still in use: " + string(f))
			}
		}
		c.Accounts = slices.DeleteFunc(c.Accounts, func(x ProviderAccount) bool { return x.Name == q.Name })
	case MarkProviderUseAction, UnmarkProviderUseAction:
		var q ProviderUse
		if canonical(op.Change.Payload, &q) != nil || !q.valid() {
			return nil, state.Invalid
		}
		i := slices.IndexFunc(c.Uses, func(u ProviderUse) bool { return u == q })
		if op.Change.Action == UnmarkProviderUseAction {
			// Idempotent: a retried unmark finds nothing to drop.
			if i >= 0 {
				c.Uses = slices.Delete(c.Uses, i, i+1)
			}
			break
		}
		a, ok := c.Account(q.Account)
		if !ok || !a.Has(q.Feature) {
			return state.Refuse("no provider account of that name with that feature")
		}
		if i < 0 {
			if len(c.Uses) >= maxProviderUses {
				return state.Refuse("the provider uses list is full")
			}
			c.Uses = append(c.Uses, q)
			slices.SortFunc(c.Uses, compareProviderUse)
		}
	default:
		return nil, state.Invalid
	}
	return p.writeProviderAccounts(s, c)
}

func (p Policy) writeProviderAccounts(s state.State, c ProviderAccountsCatalog) (map[string][]byte, state.Code) {
	c.Revision++
	if c.validate(p.Cluster) != nil {
		return nil, state.Invalid
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return nil, state.Invalid
	}
	return writeCheckpoint(s, ProviderAccountsKey, p.Cluster, p.TrustRoot, c.Revision, raw)
}

// providerAccountsBook is the ProviderAccountsKey Raft book (see book.go).
var providerAccountsBook = Book{
	Key:     ProviderAccountsKey,
	Actions: []string{PutProviderAccountAction, RemoveProviderAccountAction, MarkProviderUseAction, UnmarkProviderUseAction},
	Reduce:  Policy.reduceProviderAccounts,
}

// providerAddBlocker says why a new provider account may not be added.
func providerAddBlocker(noCredential bool) string {
	if noCredential {
		return "a new provider account needs a credential"
	}
	return fmt.Sprintf("the cluster already has %d provider accounts", MaxProviderAccounts)
}
