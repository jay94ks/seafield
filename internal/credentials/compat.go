// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/identity"
)

// A compat password (external-compat contract (2)) is written like an
// initial password: the account asks a voter to seal its verifier in the
// builtin store (PrepareCompat), the voter signs a CompatFact, and the
// account's own signed set-compat-password names it. The stored builtin
// record is an ordinary password record (Method password) under
// system/credentials/compat/, so the builtin store's format does not change;
// only the catalog credential that names it says compat-password.

// CompatRequest is the PUBLIC intent of one compat password write. Operation
// is a caller nonce saved before dispatch, never a digest of the password.
type CompatRequest struct {
	Schema               uint8
	Cluster, Owner       [32]byte
	Operation            [32]byte
	User, Username       string
	Credential           string
	ExpectedUserRevision uint64
	At                   int64
	Purposes             []string
	Tenants              []string `json:",omitempty"`
	ClusterScope         bool     `json:",omitempty"`
	ReadOnly             bool     `json:",omitempty"`
	ExpiresAt            int64    `json:",omitempty"`
}

// MinCompatPassword is the shortest compat password, in code points (Jay
// 2026-11-30). CompatTokenPrefix starts a compat token, never a password.
const (
	MinCompatPassword = 6
	CompatTokenPrefix = "sfr_"
)

// ValidCompatPassword checks a new compat password's own shape.
func ValidCompatPassword(p []byte) bool {
	return len(p) <= 1024 && utf8.Valid(p) && utf8.RuneCount(p) >= MinCompatPassword && !bytes.HasPrefix(p, []byte(CompatTokenPrefix)) && !bytes.ContainsAny(p, "\x00\r\n")
}

// Valid checks the public shape; the catalog checks the scope against the
// account (access.Catalog.SetCompatPassword).
func (r CompatRequest) Valid() bool {
	return r.Schema == 1 && r.Cluster != ([32]byte{}) && r.Owner != ([32]byte{}) && r.Operation != ([32]byte{}) &&
		identifier(r.User) && len(r.Username) > 0 && len(r.Username) <= 63 && identifier(r.Credential) &&
		r.ExpectedUserRevision > 0 && r.At > 0 && r.At <= 1<<62 && r.ExpiresAt >= 0 && r.ExpiresAt <= 1<<62 &&
		len(r.Purposes) > 0 && len(r.Purposes) <= 8 && len(r.Tenants) <= 64
}

func (r CompatRequest) Receipt() string {
	raw, _ := json.Marshal(r)
	digest := sha256.Sum256(append([]byte("sfc-compat-credential-1\x00"), raw...))
	return hex.EncodeToString(digest[:])
}

func (r CompatRequest) Reference() string {
	return "vault/" + BuiltinProfile + "/system/credentials/compat/" + hex.EncodeToString(r.Cluster[:]) + "/" + r.Receipt() + "@1"
}

// CredentialRecord is the catalog credential the request installs.
func (r CompatRequest) CredentialRecord() access.Credential {
	return access.Credential{ID: r.Credential, Method: access.CompatPassword, VerifierRef: r.Reference(), Enabled: true,
		Purposes: slices.Clone(r.Purposes), Tenants: slices.Clone(r.Tenants), Cluster: r.ClusterScope, ReadOnly: r.ReadOnly, ExpiresAt: r.ExpiresAt}
}

// Equal compares two requests field by field.
func (r CompatRequest) Equal(o CompatRequest) bool {
	a, _ := json.Marshal(r)
	b, _ := json.Marshal(o)
	return bytes.Equal(a, b)
}

// CompatFact proves only that voter Owner sealed this request's verifier.
// It grants nothing without the account's own signed set-compat-password
// and the account CAS.
type CompatFact struct {
	Request   CompatRequest
	Signature []byte
}

func compatFactBytes(r CompatRequest) []byte {
	raw, _ := json.Marshal(r)
	return append([]byte("sfc-compat-credential-fact-1\x00"), raw...)
}

func (f CompatFact) Verify() bool {
	return f.Request.Valid() && ed25519.Verify(ed25519.PublicKey(f.Request.Owner[:]), compatFactBytes(f.Request), f.Signature)
}

func SignCompatFact(r CompatRequest, private ed25519.PrivateKey) (CompatFact, error) {
	if !r.Valid() || len(private) != ed25519.PrivateKeySize {
		return CompatFact{}, ErrDenied
	}
	f := CompatFact{Request: r, Signature: ed25519.Sign(private, compatFactBytes(r))}
	if !f.Verify() {
		return CompatFact{}, ErrDenied
	}
	return f, nil
}

// ErrSameAsAccount: a compat password may not be the account's own
// password (it lands in CI settings and docker config files).
var ErrSameAsAccount = fmt.Errorf("%w: the compat password is the account password", ErrDenied)

// PrepareCompat is ONE CAS=0 builtin write of a compat password's verifier.
// account is the account's current record: a password equal to any of its
// account passwords is refused. On an uncertain error the caller may only
// ObserveCompat.
func (b *Backend) PrepareCompat(ctx context.Context, r CompatRequest, account access.User, password []byte, source string, now time.Time) error {
	store, ok := b.store(BuiltinProfile)
	if !ok || !r.Valid() || account.ID != r.User || !access.Recent(r.At, now.Unix(), 300) || source == "" || !ValidCompatPassword(password) {
		return ErrDenied
	}
	release, err := b.budget.Begin(ctx, r.Username, source, now)
	if err != nil {
		return ErrThrottled
	}
	defer release()
	for _, c := range account.Credentials {
		if c.Method == access.Password && b.matches(ctx, r.Cluster, account.ID, c, password, now) {
			return ErrSameAsAccount
		}
	}
	ref, err := Reference(r.Reference())
	if err != nil {
		return ErrDenied
	}
	salt := make([]byte, 16)
	if _, err = rand.Read(salt); err != nil {
		return ErrDenied
	}
	material, err := NewPassword(r.Cluster, r.User, r.Credential, r.Reference(), password, salt, identity.DefaultPasswordCost())
	clear(salt)
	defer material.Destroy()
	if err != nil {
		return ErrDenied
	}
	raw, err := material.ProtectedBytes()
	defer clear(raw)
	if err != nil || ctx.Err() != nil {
		return ErrDenied
	}
	binding := Binding{Reference: r.Reference(), User: r.User, Credential: r.Credential, Method: access.Password, At: r.At}
	if store.Put(ctx, ref, r.Receipt(), raw, binding) != nil {
		return ErrDenied
	}
	return nil
}

// matches reports whether password opens account password c (no budget:
// the caller holds one).
func (b *Backend) matches(ctx context.Context, cluster [32]byte, user string, c access.Credential, password []byte, now time.Time) bool {
	ref, err := Reference(c.VerifierRef)
	if err != nil {
		return false
	}
	store, ok := b.store(ref.Profile)
	if !ok {
		return false
	}
	fetched, err := store.Fetch(ctx, ref)
	if err != nil {
		return false
	}
	defer clear(fetched)
	m, err := Restore(fetched)
	if err != nil {
		return false
	}
	defer m.Destroy()
	c.Enabled = true
	_, err = m.Verify(cluster, user, c, password, now.Unix())
	return err == nil
}

// ObserveCompat checks a compat write landed, without any private value.
func (b *Backend) ObserveCompat(ctx context.Context, r CompatRequest) error {
	store, ok := b.store(BuiltinProfile)
	if !ok || !r.Valid() {
		return ErrDenied
	}
	ref, err := Reference(r.Reference())
	if err != nil {
		return ErrDenied
	}
	fetched, err := store.Read(ctx, ref, r.Receipt())
	if err != nil {
		return ErrDenied
	}
	defer clear(fetched)
	m, err := Restore(fetched)
	if err != nil {
		return ErrDenied
	}
	defer m.Destroy()
	x := m.record
	if x.Cluster != r.Cluster || x.User != r.User || x.Credential != r.Credential || x.Method != access.Password || x.Reference != r.Reference() {
		return ErrDenied
	}
	return nil
}

// VerifyCompat checks a presented compat password against credential c (a
// compat-password credential) of user. It shares the login throttle.
// Refusals before the password matches are ErrDenied; after, the
// credential's own reason (turned off, expired with the cluster skew).
func (b *Backend) VerifyCompat(ctx context.Context, cluster [32]byte, user access.User, c access.Credential, presented []byte, source string, now time.Time) error {
	if b == nil || c.Method != access.CompatPassword || len(presented) == 0 || len(presented) > 1024 || bytes.HasPrefix(presented, []byte(CompatTokenPrefix)) {
		return ErrDenied
	}
	ref, err := Reference(c.VerifierRef)
	if err != nil || ref.Profile != BuiltinProfile {
		return ErrDenied
	}
	release, err := b.budget.Begin(ctx, user.Username, source, now)
	if err != nil {
		return ErrThrottled
	}
	defer release()
	password := c
	password.Method = access.Password
	password.Enabled = true
	password.Purposes, password.Tenants, password.Cluster, password.ReadOnly, password.ExpiresAt = nil, nil, false, false, 0
	if !b.matches(ctx, cluster, user.ID, password, presented, now) {
		return ErrDenied
	}
	switch {
	case !user.Enabled:
		return ErrUserDisabled
	case !c.Enabled:
		return ErrCredentialSuspended
	case c.ExpiresAt != 0 && now.Unix() >= c.ExpiresAt+access.ClockSkew():
		return ErrCredentialExpired
	}
	return nil
}
