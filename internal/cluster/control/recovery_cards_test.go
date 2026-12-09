// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/credentials"
)

func (f *backupCoreFixture) setCatalog(c access.Catalog) {
	f.t.Helper()
	writes, code := f.p.checkpoint(f.s, c)
	if code != state.Applied {
		f.t.Fatal(code)
	}
	var err error
	var result state.Result
	f.s, result, err = state.ApplyReduced(f.s, f.s.Index()+1, state.Command{Kind: state.Module, Actor: "anchor", Epoch: f.s.ModuleEpoch(), RequestID: "catalog-" + strings.Repeat("x", int(f.s.Index())), Key: CatalogKey, Expected: f.s.Object(CatalogKey).Revision, Value: "fixture"}, f.p.Validate, func(state.State, state.Command) (map[string][]byte, state.Code) { return writes, state.Applied })
	if err != nil || result.Code != state.Applied {
		f.t.Fatal(result.Code, err)
	}
}

func recoveryCardCredential(id, serial string) access.Credential {
	return access.Credential{ID: id, Method: access.RecoveryCard, VerifierRef: "vault/builtin/system/credentials/recovery/alice/" + id + "@1", Enabled: true, Recovery: &access.RecoveryState{Serial: serial, IssuedAt: 2}}
}

// sealCard puts a sealed builtin record for card v of alice.
func (f *backupCoreFixture) sealCard(v access.Credential) {
	f.t.Helper()
	r := credentials.BuiltinRecord{Schema: 1, Cluster: f.p.Cluster, ID: credentials.BuiltinID(v.VerifierRef), Reference: v.VerifierRef, Receipt: strings.Repeat("ab", 32), User: "alice", Credential: v.ID, Method: access.RecoveryCard, At: 2, Sealer: [32]byte(f.node.Public().(ed25519.PublicKey))}
	r, err := credentials.SealBuiltin(bytes.Repeat([]byte{9}, 32), r, []byte("sealed card cells"))
	if err != nil {
		f.t.Fatal(err)
	}
	f.credentialReport(f.node, "put", &r, "", state.Applied)
}

func (f *backupCoreFixture) recovery(key ed25519.PrivateKey, r RecoveryReport, want state.Code) {
	f.t.Helper()
	r.Schema, r.Cluster, r.Reporter = 1, f.p.Cluster, [32]byte(key.Public().(ed25519.PublicKey))
	r.Epoch, r.RootRevision = f.s.ModuleEpoch(), f.s.Object(CatalogKey).Revision
	if r.At == 0 {
		r.At = 10
	}
	r.Signature = ed25519.Sign(key, RecoveryReportBytes(r))
	features, err := f.p.recoveryFeatures(f.s)
	if err != nil {
		f.t.Fatal(err)
	}
	cmd, err := r.Command(features)
	if err != nil {
		f.t.Fatal(err)
	}
	next, result, err := state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
	if err != nil || result.Code != want {
		f.t.Fatal(r.Kind, result.Code, want, err)
	}
	f.s = next
}

func (f *backupCoreFixture) aliceCard() access.Credential {
	f.t.Helper()
	c, err := f.p.Catalog(f.s)
	if err != nil {
		f.t.Fatal(err)
	}
	u, _ := c.User("alice")
	for _, v := range u.Credentials {
		if v.Method == access.RecoveryCard {
			return v
		}
	}
	f.t.Fatal("alice has no card")
	return access.Credential{}
}

func newRecoveryFixture(t *testing.T) *backupCoreFixture {
	f := newBackupCore(t)
	c, err := f.p.Catalog(f.s)
	if err != nil {
		t.Fatal(err)
	}
	c = c.WithCredentialRevisions().WithRecoveryCards()
	first := recoveryCardCredential("card-1", "K7Q29MXA")
	alice := access.User{ID: "alice", Username: "alice", Enabled: true, Credentials: []access.Credential{{ID: "key", Method: access.PrivateKey, PublicKey: [32]byte{77}, Enabled: true}, first}}
	if c, err = c.PutUser("admin", 0, alice); err != nil {
		t.Fatal(err)
	}
	f.setCatalog(c)
	f.sealCard(first)
	return f
}

func TestRecoveryAttemptsAreVoterReportsThatCountAndLock(t *testing.T) {
	f := newRecoveryFixture(t)
	// Only a voter reports.
	f.recovery(f.admin, RecoveryReport{Kind: RecoveryAttempt, User: "alice", Card: "card-1", CardRevision: f.aliceCard().Revision}, state.Forbidden)
	for i := 1; i <= 4; i++ {
		f.recovery(f.node, RecoveryReport{Kind: RecoveryAttempt, User: "alice", Card: "card-1", CardRevision: f.aliceCard().Revision, At: int64(10 + i)}, state.Applied)
	}
	if got := f.aliceCard().Recovery; got.Failures != 4 || !got.Locked {
		t.Fatalf("not locked: %+v", got)
	}
	f.recovery(f.node, RecoveryReport{Kind: RecoveryAttempt, User: "alice", Card: "card-1", CardRevision: f.aliceCard().Revision, At: 20}, state.Forbidden)

	// A report the current state refuses is not admitted at all.
	// Root majority (one voter here): the approval carries the new card,
	// which must already be sealed.
	next := recoveryCardCredential("card-2", "Y58S5M9T")
	f.recovery(f.node, RecoveryReport{Kind: RecoveryApprove, User: "alice", Request: "req-1", At: 30, Next: &next}, state.Forbidden)
	f.sealCard(next)
	f.recovery(f.node, RecoveryReport{Kind: RecoveryApprove, User: "alice", Request: "req-1", At: 30, Next: &next}, state.Applied)
	if got := f.aliceCard(); got.ID != "card-2" || got.Recovery.Locked {
		t.Fatalf("not reissued: %+v", got)
	}
}

func TestRightAnswerReplacesTheCardInTheSameEntry(t *testing.T) {
	f := newRecoveryFixture(t)
	next := recoveryCardCredential("card-2", "Y58S5M9T")
	f.sealCard(next)
	revision := f.aliceCard().Revision
	f.recovery(f.node, RecoveryReport{Kind: RecoveryAttempt, User: "alice", Card: "card-1", CardRevision: revision, Ok: true, Next: &next}, state.Applied)
	if got := f.aliceCard(); got.ID != "card-2" {
		t.Fatalf("not replaced: %+v", got)
	}
	// The same answer again (old revision) is not counted.
	other := recoveryCardCredential("card-3", "Y58S5M9V")
	f.sealCard(other)
	f.recovery(f.node, RecoveryReport{Kind: RecoveryAttempt, User: "alice", Card: "card-1", CardRevision: revision, Ok: true, Next: &other, At: 11}, state.Forbidden)
}

func aliceUser(card access.Credential) access.User {
	return access.User{ID: "alice", Username: "alice", Enabled: true, Credentials: []access.Credential{{ID: "key", Method: access.PrivateKey, PublicKey: [32]byte{77}, Enabled: true}, card}}
}

// recoverySession is alice's card session, signed by the fixture node.
func (f *backupCoreFixture) recoverySession() access.Session {
	f.t.Helper()
	c, _ := f.p.Catalog(f.s)
	u, _ := c.User("alice")
	card := f.aliceCard()
	s := access.Session{Schema: 1, ID: "r-alice", Cluster: f.p.Cluster, User: "alice", Credential: card.ID, AccountRevision: c.AuthRevision(u), CredentialRevision: c.SessionCredentialRevision(card), Key: [32]byte(f.admin.Public().(ed25519.PublicKey)), Issuer: [32]byte(f.node.Public().(ed25519.PublicKey)), IssuerEpoch: 1, IssuedAt: 1, ExpiresAt: 1 + access.RecoverySessionSeconds, Scopes: []access.Scope{{Tenant: "*", Actions: []access.Action{access.Recover}}}}
	s.Signature = ed25519.Sign(f.node, access.SessionBytes(s))
	return s
}

func (f *backupCoreFixture) applyAs(session access.Session, id, action string, expected uint64, payload any, want state.Code) {
	f.t.Helper()
	raw, err := ChangeBytes(action, session.User, expected, payload)
	if err != nil {
		f.t.Fatal(err)
	}
	var change Change
	_ = json.Unmarshal(raw, &change)
	op := UserOperation{Schema: 1, Session: session, At: 2, Epoch: f.s.ModuleEpoch(), RequestID: id, RootRevision: f.s.Object(CommandKey(action)).Revision, Change: change}
	op.Signature = ed25519.Sign(f.admin, OperationBytes(op))
	cmd, err := op.SignedCommand()
	if err != nil {
		f.t.Fatal(err)
	}
	next, r, err := state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
	if err != nil || r.Code != want {
		f.t.Fatal(id, r.Code, want, err)
	}
	f.s = next
}

func TestRecoverySessionSetsOnlyItsOwnCredentials(t *testing.T) {
	f := newRecoveryFixture(t)
	s := f.recoverySession()
	c, _ := f.p.Catalog(f.s)
	u, _ := c.User("alice")
	r := credentials.InitialRequest{Schema: 1, Cluster: f.p.Cluster, Owner: [32]byte(f.node.Public().(ed25519.PublicKey)), Operation: [32]byte{52}, User: u.ID, Username: u.Username, Credential: "password", Profile: "system", Method: access.Password, ExpectedUserRevision: u.Revision, At: 2}
	if err := f.p.InitialCredentialAllowed(f.s, s, 2, r); err != nil {
		t.Fatal("recovered password refused", err)
	}
	token := r
	token.Method, token.Credential = access.Token, "token"
	if f.p.InitialCredentialAllowed(f.s, s, 2, token) == nil {
		t.Fatal("recovery session issued a token")
	}
	other := r
	other.User, other.Username = "admin", "admin"
	if f.p.InitialCredentialAllowed(f.s, s, 2, other) == nil {
		t.Fatal("recovery session set another account's password")
	}
	// Nothing outside its own credentials.
	f.applyAs(s, "recovery-put-user", "put-user", u.Revision, accountFields(u), state.Forbidden)

	fact, err := credentials.SignInitialFact(r, f.node)
	if err != nil {
		t.Fatal(err)
	}
	f.applyAs(s, "recovered-password", "issue-initial-credential", u.Revision, fact, state.Applied)
	c, _ = f.p.Catalog(f.s)
	u, _ = c.User("alice")
	var password bool
	for _, v := range u.Credentials {
		password = password || v.Method == access.Password && v.Enabled
	}
	if !password {
		t.Fatal("recovered password not installed", u.Credentials)
	}
	// The lost key is turned off by the same kind of session.
	s = f.recoverySession()
	f.applyAs(s, "recovery-disable-key", "disable-credential", u.Revision, access.CredentialDisable{User: "alice", Credential: "key"}, state.Applied)
}

func TestFirstCardIsCommittedOnlySealedWithTheFirstKey(t *testing.T) {
	f := newBackupCore(t)
	c, err := f.p.Catalog(f.s)
	if err != nil {
		t.Fatal(err)
	}
	c = c.WithCredentialRevisions().WithRecoveryCards()
	if c, err = c.PutUser("admin", 0, access.User{ID: "alice", Username: "alice", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	f.setCatalog(c)
	first := recoveryCardCredential("card-1", "K7Q29MXA")
	add := access.CredentialAddition{User: "alice", Credential: access.CredentialKey{ID: "key", Method: access.PrivateKey, PublicKey: [32]byte{77}}, RecoveryCard: &first}
	revision := func() uint64 {
		c, _ := f.p.Catalog(f.s)
		u, _ := c.User("alice")
		return u.Revision
	}
	// Not sealed: the whole change is refused, the key does not go in alone.
	f.apply("first-key-unsealed", "add-credential", revision(), add, state.Forbidden)
	f.sealCard(first)
	f.apply("first-key", "add-credential", revision(), add, state.Applied)
	if got := f.aliceCard(); got.ID != "card-1" {
		t.Fatal("first card not committed", got)
	}
}

func TestRecoverySessionAddsOneKeyAtMost(t *testing.T) {
	f := newRecoveryFixture(t)
	revision := func() uint64 {
		c, _ := f.p.Catalog(f.s)
		u, _ := c.User("alice")
		return u.Revision
	}
	add := func(id string, seed byte, want state.Code) {
		t.Helper()
		key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, 32))
		v := access.CredentialAddition{User: "alice", Credential: access.CredentialKey{ID: id, Method: access.PrivateKey, PublicKey: [32]byte(key.Public().(ed25519.PublicKey))}, Challenge: [32]byte{seed}}
		v.Proof = ed25519.Sign(key, access.CredentialAdditionBytes(f.p.Cluster, revision(), v))
		f.applyAs(f.recoverySession(), "recovery-add-"+id, "add-credential", revision(), v, want)
	}
	add("new-key", 31, state.Applied)
	add("another-key", 32, state.Forbidden)
}
