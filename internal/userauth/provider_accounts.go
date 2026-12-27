// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"github.com/jay94ks/seafield/internal/vps"
)

// ProviderCredentialInput is a provider key to seal for Account
// (devel/design/provider-accounts.md §2). A token vendor sends the token as
// AccessKey; a signing vendor its key pair; an ACME CA its EAB key ID and
// HMAC key, or nothing (the sealing voter makes the account key). Like
// CertificateInput it travels only on the sensitive input purpose and never
// enters a Request, a UserOperation or a journal. Request is the write ID of
// the put-provider-account the sealed result will go into.
type ProviderCredentialInput struct {
	Request, Account, Vendor string
	AccessKey, SecretKey     []byte `json:",omitempty"`
}

func (ProviderCredentialInput) Format(s fmt.State, _ rune) {
	_, _ = io.WriteString(s, "[redacted provider credential input]")
}

func validProviderCredentialInput(q ProviderCredentialInput) bool {
	if q.Request == "" || len(q.Request) > 128 || !utf8.ValidString(q.Request) || strings.ContainsAny(q.Request, "\x00\r\n") || !vps.ValidAccountName(q.Account) || len(q.AccessKey) > 256 || len(q.SecretKey) > 256 {
		return false
	}
	if _, ok := control.ProviderVendorFeatures(q.Vendor); !ok {
		return false
	}
	if control.ProviderACMEVendor(q.Vendor) {
		return (len(q.AccessKey) == 0) == (len(q.SecretKey) == 0)
	}
	return len(q.AccessKey) > 0
}

// SealProviderCredential asks the target, which must be a current voter, to
// seal a provider key. Sealing changes no state: after a lost reply the
// caller simply asks again.
func (c Client) SealProviderCredential(ctx context.Context, target sfcp.Peer, session access.Session, q ProviderCredentialInput) (vps.SealedCredential, error) {
	if !validProviderCredentialInput(q) {
		return vps.SealedCredential{}, sfcp.ErrAdmission
	}
	reply, err := c.WriteVault(ctx, target, session, SecretRequest{ID: q.Request, Mode: "provider-credential", ProviderCredential: &q})
	if err != nil {
		return vps.SealedCredential{}, err
	}
	v := reply.ProviderCredential
	if v == nil || v.Validate() != nil || v.Cluster != c.Cluster || v.Account != q.Account || v.Request != q.Request {
		return vps.SealedCredential{}, sfcp.ErrFrame
	}
	return *v, nil
}

// ProviderKeyRequest asks to borrow one feature's key of an account (§4).
//
// Without Carrier the session borrows for itself: its credential must list
// borrow-provider-key (the web's automation account, for unattended work).
// With Carrier the session is the person who asked (§4.1): sfcd checks that
// person's own right, and Carrier proves the key goes only to the web, so a
// person's session alone (sfcli, a stolen browser login) never takes a key
// out. Tenant names the tenant a non-administrator asks through (DNS only:
// a member reads, a manager changes); it stays empty for an administrator.
type ProviderKeyRequest struct {
	Account, Feature, Purpose string
	Tenant                    string              `json:",omitempty"`
	Carrier                   *ProviderKeyCarrier `json:",omitempty"`
}

// ProviderKeyCarrier is the web's borrow key vouching for a loan to another
// session: Signature is the ed25519 signature of PublicKey over
// ProviderKeyCarrierMessage at At (unix seconds).
type ProviderKeyCarrier struct {
	PublicKey [32]byte
	At        int64
	Signature []byte
}

// ProviderKeyCarrierWindow is how old a carrier signature may be.
const ProviderKeyCarrierWindow = 2 * time.Minute

// Valid reports whether q names a borrowable feature and one of its purposes.
func (q ProviderKeyRequest) Valid() bool {
	if q.Carrier == nil {
		return q.Tenant == "" && q.ValidCarried()
	}
	return q.ValidCarried() && q.Carrier.PublicKey != ([32]byte{}) && q.Carrier.At > 0 && len(q.Carrier.Signature) == 64
}

// ValidCarried is Valid for a request a carrier will vouch for, before
// the carrier is attached (a Tenant is allowed only on such a request).
func (q ProviderKeyRequest) ValidCarried() bool {
	if !vps.ValidAccountName(q.Account) || !control.ProviderBorrowable(q.Feature) || !control.ValidProviderPurpose(q.Feature, q.Purpose) {
		return false
	}
	return q.Tenant == "" || q.Feature == control.ProviderDNS && access.ValidTenantID(q.Tenant)
}

// ProviderKeyCarrierMessage is what the carrier signs: the cluster, the
// requester's session and the request, so a signature serves only that
// session asking that one thing.
func ProviderKeyCarrierMessage(cluster [32]byte, session access.Session, q ProviderKeyRequest, at int64) []byte {
	var b []byte
	b = append(b, "sfc-provider-key-carrier/v1\x00"...)
	b = append(b, cluster[:]...)
	for _, s := range []string{session.ID, session.User, session.Credential, q.Account, q.Feature, q.Purpose, q.Tenant} {
		b = binary.BigEndian.AppendUint32(b, uint32(len(s)))
		b = append(b, s...)
	}
	return binary.BigEndian.AppendUint64(b, uint64(at))
}

// ProviderKeyLifetime is how long the web may keep a borrowed key in memory.
const ProviderKeyLifetime = 10 * time.Minute

// ProviderKey is a borrowed key. Revision is the provider accounts'
// revision it was opened at: the borrower drops the key once the account
// list moves past it, and at ExpiresAt (unix seconds) in any case. For dns
// AccessKey is the API token; for acme AccountKey is the account's private
// key (PKCS#8 DER) and AccessKey/SecretKey its EAB key ID and HMAC key.
// It is never written to a file, a log or an error.
type ProviderKey struct {
	Account, Feature string
	Revision         uint64
	ExpiresAt        int64
	AccessKey        []byte `json:",omitempty"`
	SecretKey        []byte `json:",omitempty"`
	AccountKey       []byte `json:",omitempty"`
	// Public is the account as the provider-accounts read shows it, for a
	// borrower that may not read that list (a person lent through the web).
	Public *control.ProviderPublicAccount `json:",omitempty"`
}

func (ProviderKey) Format(s fmt.State, _ rune) { _, _ = io.WriteString(s, "[redacted provider key]") }

// Clear wipes the key material.
func (k *ProviderKey) Clear() {
	clear(k.AccessKey)
	clear(k.SecretKey)
	clear(k.AccountKey)
}

// ProviderKeySigner signs as a carrier (the web's borrow key).
type ProviderKeySigner interface {
	PublicKey() [32]byte
	Sign(message []byte) []byte
}

// BorrowProviderKeyFor borrows for the person whose session this is, with
// carrier vouching that the key stays in the carrier's process (§4.1).
func (c Client) BorrowProviderKeyFor(ctx context.Context, target sfcp.Peer, session access.Session, id string, q ProviderKeyRequest, carrier ProviderKeySigner) (ProviderKey, error) {
	at := time.Now().Unix()
	q.Carrier = &ProviderKeyCarrier{PublicKey: carrier.PublicKey(), At: at, Signature: carrier.Sign(ProviderKeyCarrierMessage(c.Cluster, session, q, at))}
	return c.BorrowProviderKey(ctx, target, session, id, q)
}

// BorrowProviderKey asks the target, which must be a current voter, to open
// a DNS or ACME key. Without q.Carrier the session's credential must list
// borrow-provider-key.
func (c Client) BorrowProviderKey(ctx context.Context, target sfcp.Peer, session access.Session, id string, q ProviderKeyRequest) (ProviderKey, error) {
	if !q.Valid() {
		return ProviderKey{}, sfcp.ErrAdmission
	}
	reply, err := c.WriteVault(ctx, target, session, SecretRequest{ID: id, Mode: "provider-key", ProviderKey: &q})
	if err != nil {
		return ProviderKey{}, err
	}
	k := reply.ProviderKey
	if reply.Code != "ok" {
		if k != nil {
			k.Clear()
		}
		return ProviderKey{}, access.ErrDenied
	}
	if k == nil || k.Account != q.Account || k.Feature != q.Feature || k.Revision == 0 || k.ExpiresAt <= 0 {
		if k != nil {
			k.Clear()
		}
		return ProviderKey{}, sfcp.ErrFrame
	}
	return *k, nil
}

// QueryProviderAccounts reads the provider accounts (system administrators).
func (c Client) QueryProviderAccounts(ctx context.Context, target sfcp.Peer, session access.Session, q control.ProviderAccountsQuery) (api.ProviderAccountsReply, error) {
	return call(ctx, c, target, session, api.ProviderAccountsMethod, q)
}

var _ = define(api.ProviderAccountsMethod, true, func(ctx context.Context, s Service, view cluster.View, session access.Session, q control.ProviderAccountsQuery) (api.ProviderAccountsReply, string) {
	page, err := s.Policy.ProviderAccountsPage(view.State, session, time.Now().Unix(), q)
	if err != nil {
		return api.ProviderAccountsReply{}, "denied"
	}
	return api.ProviderAccountsReply{Page: page, RootRevision: view.State.Object(control.ProviderAccountsKey).Revision}, "ok"
})
