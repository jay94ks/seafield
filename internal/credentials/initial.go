// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/identity"
)

// InitialRequest contains PUBLIC intent only. Operation must be a stable
// caller-selected nonce saved before dispatch, never a digest of a password.
type InitialRequest struct {
	Schema               uint8
	Cluster, Owner       [32]byte
	Operation            [32]byte
	User, Username       string
	Credential, Profile  string
	Method               access.Method
	ExpectedUserRevision uint64
	At                   int64
	// Seconds is a token's login lifetime from At: one hour, one day or
	// seven days (an invitation link). A password has none.
	Seconds int64 `json:",omitempty"`
	// Replace is a password that replaces the enabled one (an
	// administrator's reset). Self is the account setting its own password:
	// it proves itself with Key's signature Proof over a fresh Challenge
	// (an account with no enabled password) or with its current password at
	// stage. Both need the account-self-password feature; old requests have
	// neither and serialize as before.
	Replace   bool   `json:",omitempty"`
	Self      bool   `json:",omitempty"`
	Key       string `json:",omitempty"`
	Challenge []byte `json:",omitempty"`
	Proof     []byte `json:",omitempty"`
}

// TokenSeconds are the lifetimes a single-use token may be issued with.
var TokenSeconds = []int64{3600, 86400, 7 * 86400}

// ExpiresAt is when a token stops logging in (0 for a password).
func (r InitialRequest) ExpiresAt() int64 {
	if r.Method != access.Token {
		return 0
	}
	return r.At + r.Seconds
}

// Equal compares two requests field by field.
func (r InitialRequest) Equal(o InitialRequest) bool {
	a, _ := json.Marshal(r)
	b, _ := json.Marshal(o)
	return bytes.Equal(a, b)
}

// NewForm reports whether r uses the account-self-password rules.
func (r InitialRequest) NewForm() bool { return r.Replace || r.Self }

func (r InitialRequest) validNewForm() bool {
	if !r.NewForm() {
		return r.Key == "" && r.Challenge == nil && r.Proof == nil
	}
	if r.Method != access.Password || r.Replace && r.Self {
		return false
	}
	if r.Key == "" && r.Challenge == nil && r.Proof == nil {
		return true
	}
	return r.Self && identifier(r.Key) && len(r.Challenge) == 32 && len(r.Proof) == ed25519.SignatureSize
}

func (r InitialRequest) Valid() bool {
	return r.validNewForm() && r.validBase()
}

func (r InitialRequest) validBase() bool {
	return r.Schema == 1 && r.Cluster != ([32]byte{}) && r.Owner != ([32]byte{}) && r.Operation != ([32]byte{}) &&
		identifier(r.User) && len(r.Username) > 0 && len(r.Username) <= 63 && identifier(r.Credential) && identifier(r.Profile) &&
		(r.Method == access.Password && r.Seconds == 0 || r.Method == access.Token && slices.Contains(TokenSeconds, r.Seconds)) && r.ExpectedUserRevision > 0 && r.At > 0 && r.At <= 1<<62
}

func (r InitialRequest) Receipt() string {
	raw, _ := json.Marshal(r)
	digest := sha256.Sum256(append([]byte("sfc-initial-credential-1\x00"), raw...))
	return hex.EncodeToString(digest[:])
}

func (r InitialRequest) Reference() string {
	return "vault/" + r.Profile + "/system/credentials/initial/" + hex.EncodeToString(r.Cluster[:]) + "/" + r.Receipt() + "@1"
}

func (r InitialRequest) CredentialRecord() access.Credential {
	return access.Credential{ID: r.Credential, Method: r.Method, VerifierRef: r.Reference(), Enabled: true, OneTime: r.Method == access.Token}
}

// InitialFact proves only that the installed owner observed this immutable
// provider write. It grants no account authority without an administrator's
// signed management action and an exact current target-user CAS.
type InitialFact struct {
	Request   InitialRequest
	Signature []byte
	// RecoveryCard is the account's first recovery card, sealed by a voter
	// (recovery-card-new), when Request is its first password. The owner
	// does not sign it: the FSM checks the sealed record instead.
	RecoveryCard *access.Credential `json:",omitempty"`
	// Checked is set by the owner, and signed with the request, when it
	// verified the account's current password before it wrote the new one
	// (Self with an enabled password). Only a new-form fact may carry it.
	Checked bool `json:",omitempty"`
}

func initialFactBytes(r InitialRequest, checked bool) []byte {
	raw, _ := json.Marshal(r)
	b := append([]byte("sfc-initial-credential-fact-1\x00"), raw...)
	if checked {
		b = append(b, "\x00checked"...)
	}
	return b
}

func (f InitialFact) Verify() bool {
	return f.Request.Valid() && (!f.Checked || f.Request.Self) && ed25519.Verify(ed25519.PublicKey(f.Request.Owner[:]), initialFactBytes(f.Request, f.Checked), f.Signature)
}

func SignInitialFact(r InitialRequest, private ed25519.PrivateKey) (InitialFact, error) {
	return SignInitialFactChecked(r, private, false)
}

// SignInitialFactChecked signs r, saying whether the owner checked the
// account's current password.
func SignInitialFactChecked(r InitialRequest, private ed25519.PrivateKey, checked bool) (InitialFact, error) {
	if !r.Valid() || len(private) != ed25519.PrivateKeySize || checked && !r.Self {
		return InitialFact{}, ErrDenied
	}
	f := InitialFact{Request: r, Checked: checked, Signature: ed25519.Sign(private, initialFactBytes(r, checked))}
	if !f.Verify() {
		return InitialFact{}, ErrDenied
	}
	return f, nil
}

// InitialIssued deliberately cannot enter ordinary logs, operation journals,
// or ordinary JSON replies. The protected provisioning adapter copies Token
// explicitly; its consumer keeps it private until publication succeeds and
// clears it on every exit. Recovery never returns those bytes again.
type InitialIssued struct {
	Request InitialRequest
	Token   []byte
}

func (InitialIssued) MarshalJSON() ([]byte, error) { return nil, ErrDenied }
func (InitialIssued) Format(s fmt.State, _ rune) {
	_, _ = io.WriteString(s, "[redacted initial credential]")
}
func (i *InitialIssued) Destroy() {
	if i != nil {
		clear(i.Token)
		i.Token = nil
	}
}

func initialTokenScopes() []access.Scope {
	return []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read, access.ManageNetwork, access.Deploy, access.ManageSecrets, access.ManageVolumes, access.ManageRoutes, access.ManageServices, access.ManageCD, access.ManageRegistry, access.ManageTrust, access.ManageMembers, access.ManageCluster, access.ManageCredentials}}}
}

// PrepareInitial is ONE explicitly dispatched CAS=0 provider write. Adapters
// authorize the target and preserve public intent before calling it. On error
// they may only ObserveInitial, not regenerate/retry a password or token.
func (b *Backend) PrepareInitial(ctx context.Context, r InitialRequest, password []byte, source string, now time.Time) (InitialIssued, error) {
	store, ok := b.store(r.Profile)
	if !ok || !r.Valid() || !access.Recent(r.At, now.Unix(), 300) || source == "" ||
		r.Method == access.Password && (len(password) == 0 || len(password) > 1024 || r.NewForm() && !access.ValidSelfPassword(password)) || r.Method == access.Token && len(password) != 0 {
		return InitialIssued{}, ErrDenied
	}
	release, err := b.budget.Begin(ctx, r.Username, source, now)
	if err != nil {
		return InitialIssued{}, ErrDenied
	}
	defer release()
	ref, err := Reference(r.Reference())
	if err != nil {
		return InitialIssued{}, ErrDenied
	}
	issued := InitialIssued{Request: r}
	var material Material
	if r.Method == access.Password {
		salt := make([]byte, 16)
		if _, err = rand.Read(salt); err == nil {
			material, err = NewPassword(r.Cluster, r.User, r.Credential, r.Reference(), password, salt, identity.DefaultPasswordCost())
		}
		clear(salt)
	} else {
		raw := make([]byte, 32)
		if _, err = rand.Read(raw); err == nil {
			issued.Token = []byte(base64.RawURLEncoding.EncodeToString(raw))
			material, err = NewOneTimeToken(r.Cluster, r.User, r.Credential, r.Reference(), issued.Token, r.ExpiresAt(), initialTokenScopes())
		}
		clear(raw)
	}
	defer material.Destroy()
	if err != nil {
		issued.Destroy()
		return InitialIssued{}, ErrDenied
	}
	raw, err := material.ProtectedBytes()
	defer clear(raw)
	if err != nil || ctx.Err() != nil {
		issued.Destroy()
		return InitialIssued{}, ErrDenied
	}
	binding := Binding{Reference: r.Reference(), User: r.User, Credential: r.Credential, Method: r.Method, At: r.At}
	if err = store.Put(ctx, ref, r.Receipt(), raw, binding); err != nil {
		issued.Destroy()
		return InitialIssued{}, ErrDenied
	}
	return issued, nil
}

// ObserveInitial does not return private material or a previously generated
// token, even when the original provider response was lost.
func (b *Backend) ObserveInitial(ctx context.Context, r InitialRequest) error {
	store, ok := b.store(r.Profile)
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
	if x.Cluster != r.Cluster || x.User != r.User || x.Credential != r.Credential || x.Method != r.Method || x.Reference != r.Reference() || x.OneTime != (r.Method == access.Token) || r.Method == access.Token && x.ExpiresAt != r.ExpiresAt() {
		return ErrDenied
	}
	return nil
}

// CheckCurrentPassword is the owner's check, before a self password change
// writes anything, that current opens one of the account's enabled passwords.
// It spends the same per-account and per-source attempt budget as a login and
// refuses with the same error whatever failed, so it tells no more than a
// refused login does.
func (b *Backend) CheckCurrentPassword(ctx context.Context, cluster [32]byte, account access.User, current []byte, source string, now time.Time) error {
	if b == nil || source == "" || len(current) == 0 || len(current) > 1024 {
		return ErrDenied
	}
	release, err := b.budget.Begin(ctx, account.Username, source, now)
	if err != nil {
		return ErrThrottled
	}
	defer release()
	ok := false
	for _, c := range account.Credentials {
		if c.Method == access.Password && c.Enabled && b.matches(ctx, cluster, account.ID, c, current, now) {
			ok = true
		}
	}
	if !ok || ctx.Err() != nil {
		return ErrDenied
	}
	return nil
}
