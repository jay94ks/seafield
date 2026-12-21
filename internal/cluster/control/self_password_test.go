// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/credentials"
)

type selfPasswordFixture struct {
	*backupCoreFixture
	alice ed25519.PrivateKey
	// noFeature strips the entry's features, as an entry submitted without the self-password feature.
	noFeature bool
}

func newSelfPasswordFixture(t *testing.T) *selfPasswordFixture {
	t.Helper()
	f := &selfPasswordFixture{backupCoreFixture: newBackupCore(t), alice: ed25519.NewKeyFromSeed(bytes.Repeat([]byte{9}, 32))}
	f.apply("put-alice", "put-user", 0, access.User{ID: "alice", Username: "alice", Enabled: true, Credentials: []access.Credential{{ID: "k1", Method: access.PrivateKey, PublicKey: [32]byte(f.alice.Public().(ed25519.PublicKey)), Enabled: true}}}, state.Applied)
	return f
}

func (f *selfPasswordFixture) user(id string) access.User {
	f.t.Helper()
	c, err := f.p.Catalog(f.s)
	if err != nil {
		f.t.Fatal(err)
	}
	u, ok := c.User(id)
	if !ok {
		f.t.Fatal("no user", id)
	}
	return u
}

// session is alice's login session by credential cred.
func (f *selfPasswordFixture) session(cred string) access.Session {
	f.t.Helper()
	c, _ := f.p.Catalog(f.s)
	u := f.user("alice")
	var rev uint64
	for _, v := range u.Credentials {
		if v.ID == cred {
			rev = c.SessionCredentialRevision(v)
		}
	}
	s := access.Session{Schema: 1, ID: "alice-" + cred, Cluster: f.p.Cluster, User: "alice", Credential: cred, AccountRevision: c.AuthRevision(u), CredentialRevision: rev, Key: [32]byte(f.alice.Public().(ed25519.PublicKey)), Issuer: [32]byte(f.node.Public().(ed25519.PublicKey)), IssuerEpoch: 1, IssuedAt: 1, ExpiresAt: 1001, Scopes: []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read, access.ManageCredentials}}}}
	s.Signature = ed25519.Sign(f.node, access.SessionBytes(s))
	return s
}

// applyUser applies a signed change of session's user, with the features the
// product would write.
func (f *selfPasswordFixture) applyUser(s access.Session, id, action string, expected uint64, payload any, want state.Code) {
	f.t.Helper()
	if r := f.tryUser(s, id, action, expected, payload); r.Code != want {
		f.t.Fatal(id, r.Code, want)
	}
}

// tryUser applies the change and returns its verdict without checking it.
func (f *selfPasswordFixture) tryUser(s access.Session, id, action string, expected uint64, payload any) state.Result {
	f.t.Helper()
	raw, err := ChangeBytes(action, s.User, expected, payload)
	if err != nil {
		f.t.Fatal(err)
	}
	var change Change
	_ = json.Unmarshal(raw, &change)
	op := UserOperation{Schema: 1, Session: s, At: 2, Epoch: f.s.ModuleEpoch(), RequestID: id, RootRevision: f.s.Object(CommandKey(action)).Revision, Change: change}
	op.Signature = ed25519.Sign(f.alice, OperationBytes(op))
	cmd, err := op.SignedCommand()
	if err != nil {
		f.t.Fatal(err)
	}
	if cmd.Features, err = commandFeatures(op); err != nil {
		f.t.Fatal(err)
	}
	if f.noFeature {
		cmd.Features = buildinfo.Features{}
	}
	next, r, err := state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
	if err != nil {
		f.t.Fatal(id, err)
	}
	f.s = next
	return r
}

func (f *selfPasswordFixture) request(cred string, op byte) credentials.InitialRequest {
	u := f.user("alice")
	return credentials.InitialRequest{Schema: 1, Cluster: f.p.Cluster, Owner: [32]byte(f.node.Public().(ed25519.PublicKey)), Operation: [32]byte{op}, User: "alice", Username: "alice", Credential: cred, Profile: "system", Method: access.Password, ExpectedUserRevision: u.Revision, At: 2}
}

func (f *selfPasswordFixture) proved(r credentials.InitialRequest) credentials.InitialRequest {
	r.Self, r.Key, r.Challenge = true, "k1", bytes.Repeat([]byte{5}, 32)
	r.Proof = ed25519.Sign(f.alice, access.SelfPasswordProofBytes(r.Cluster, r.User, r.ExpectedUserRevision, r.Credential, r.Key, r.Challenge))
	return r
}

func (f *selfPasswordFixture) fact(r credentials.InitialRequest, checked bool) credentials.InitialFact {
	f.t.Helper()
	fact, err := credentials.SignInitialFactChecked(r, f.node, checked)
	if err != nil {
		f.t.Fatal(err)
	}
	return fact
}

func enabledPasswords(u access.User) []string {
	var out []string
	for _, v := range u.Credentials {
		if v.Method == access.Password && v.Enabled {
			out = append(out, v.ID)
		}
	}
	return out
}

func TestSelfPasswordKeyProofThenCurrentPasswordThenAdminReset(t *testing.T) {
	f := newSelfPasswordFixture(t)
	s := f.session("k1")

	// No password yet: the account's key proves it.
	r := f.proved(f.request("pw1", 1))
	if err := f.p.InitialCredentialAllowed(f.s, s, 2, r); err != nil {
		t.Fatal("self request refused", err)
	}
	bad := r
	bad.Proof = append([]byte(nil), r.Proof...)
	bad.Proof[0] ^= 1
	f.applyUser(s, "bad-proof", "issue-initial-credential", r.ExpectedUserRevision, f.fact(bad, false), state.Forbidden)
	other := f.proved(f.request("pw1", 2))
	other.Credential = "pw-other" // the proof binds the credential name
	f.applyUser(s, "wrong-name", "issue-initial-credential", r.ExpectedUserRevision, f.fact(other, false), state.Forbidden)
	f.applyUser(s, "set", "issue-initial-credential", r.ExpectedUserRevision, f.fact(r, false), state.Applied)
	if got := enabledPasswords(f.user("alice")); len(got) != 1 || got[0] != "pw1" {
		t.Fatal("password not installed", got)
	}

	// The same request again is stale (account CAS).
	f.applyUser(s, "replay", "issue-initial-credential", r.ExpectedUserRevision, f.fact(r, false), state.Forbidden)

	// With a password the owner must have checked the current one.
	before := f.user("alice")
	var oldPw access.Credential
	for _, v := range before.Credentials {
		if v.ID == "pw1" {
			oldPw = v
		}
	}
	c, _ := f.p.Catalog(f.s)
	oldRev := c.SessionCredentialRevision(oldPw)
	next := f.request("pw2", 3)
	next.Self = true
	if err := f.p.InitialCredentialAllowed(f.s, s, 2, next); err != nil {
		t.Fatal("self change refused", err)
	}
	f.applyUser(s, "unchecked", "issue-initial-credential", next.ExpectedUserRevision, f.fact(next, false), state.Forbidden)
	// A valid key proof does not stand in for the current password.
	proofOnly := f.proved(f.request("pw2", 7))
	f.applyUser(s, "proof-only", "issue-initial-credential", proofOnly.ExpectedUserRevision, f.fact(proofOnly, false), state.Forbidden)
	f.applyUser(s, "checked", "issue-initial-credential", next.ExpectedUserRevision, f.fact(next, true), state.Applied)
	after := f.user("alice")
	if got := enabledPasswords(after); len(got) != 1 || got[0] != "pw2" {
		t.Fatal("old password not turned off in the same entry", got)
	}
	// The old password's sessions end (its credential revision moves).
	c, _ = f.p.Catalog(f.s)
	var turnedOff access.Credential
	for _, v := range after.Credentials {
		if v.ID == "pw1" {
			turnedOff = v
		}
	}
	if turnedOff.Enabled || c.SessionCredentialRevision(turnedOff) == oldRev {
		t.Fatal("the old password's session revision did not move", turnedOff.Enabled)
	}

	// An administrator resets a forgotten password without the current one.
	reset := f.request("pw3", 4)
	reset.Replace = true
	f.features = true
	f.apply("admin-reset", "issue-initial-credential", reset.ExpectedUserRevision, f.fact(reset, false), state.Applied)
	if got := enabledPasswords(f.user("alice")); len(got) != 1 || got[0] != "pw3" {
		t.Fatal("reset", got)
	}
	// The old form still refuses a second enabled password.
	plain := f.request("pw4", 5)
	f.apply("plain-second", "issue-initial-credential", plain.ExpectedUserRevision, f.fact(plain, false), state.Forbidden)
}

func TestSelfPasswordSessionRules(t *testing.T) {
	f := newSelfPasswordFixture(t)
	r := f.proved(f.request("pw1", 1))
	// Another account's session, a token's, a recovery session and a session
	// without the credential-management ceiling are refused.
	bob := f.session("k1")
	bob.User = "admin"
	if f.p.InitialCredentialAllowed(f.s, bob, 2, r) == nil {
		t.Fatal("another account's session set alice's password")
	}
	noCeiling := f.session("k1")
	noCeiling.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Read}}}
	if f.p.InitialCredentialAllowed(f.s, noCeiling, 2, r) == nil {
		t.Fatal("session without credential management accepted")
	}
	if f.p.InitialCredentialAllowed(f.s, f.recoverySessionOf("alice"), 2, r) == nil {
		t.Fatal("recovery session used the self path")
	}
	// A new-form request never combines Replace and Self, and a Replace needs an administrator.
	both := r
	both.Replace = true
	if both.Valid() {
		t.Fatal("Replace and Self together")
	}
	asUser := f.request("pw1", 6)
	asUser.Replace = true
	if f.p.InitialCredentialAllowed(f.s, f.session("k1"), 2, asUser) == nil {
		t.Fatal("a non-administrator replaced a password")
	}
	// Too short.
	if access.ValidSelfPassword([]byte("12345")) || !access.ValidSelfPassword([]byte("가나다라마바")) {
		t.Fatal("minimum is 6 code points")
	}
}

// recoverySessionOf is a session of user that carries the Recover action.
func (f *selfPasswordFixture) recoverySessionOf(user string) access.Session {
	s := f.session("k1")
	s.Scopes = []access.Scope{{Tenant: "*", Actions: []access.Action{access.Recover}}}
	s.Signature = ed25519.Sign(f.node, access.SessionBytes(s))
	return s
}

// Old-form requests serialize as before: no new field appears, so their
// receipts, references and signed facts stay byte-identical.
func TestInitialRequestOldFormBytesUnchanged(t *testing.T) {
	r := credentials.InitialRequest{Schema: 1, Cluster: [32]byte{1}, Owner: [32]byte{2}, Operation: [32]byte{3}, User: "u", Username: "u", Credential: "password", Profile: "system", Method: access.Password, ExpectedUserRevision: 4, At: 5}
	raw, _ := json.Marshal(r)
	for _, name := range []string{"Replace", "Self", "Key", "Challenge", "Proof"} {
		if bytes.Contains(raw, []byte(`"`+name+`"`)) {
			t.Fatal("new field in an old-form request:", name)
		}
	}
	if !r.Valid() || r.NewForm() {
		t.Fatal("old form must stay valid")
	}
	fact, err := credentials.SignInitialFact(r, ed25519.NewKeyFromSeed(bytes.Repeat([]byte{2}, 32)))
	if err == nil && fact.Checked {
		t.Fatal("old fact carries Checked")
	}
}

// An entry that carries the new request form without the feature keeps the verdict older builds give it.
func TestSelfPasswordWithoutFeatureKeepsOldVerdict(t *testing.T) {
	f := newSelfPasswordFixture(t)
	s := f.session("k1")
	r := f.proved(f.request("pw1", 1))
	f.noFeature = true
	f.applyUser(s, "no-feature", "issue-initial-credential", r.ExpectedUserRevision, f.fact(r, false), state.Invalid)
	if got := enabledPasswords(f.user("alice")); len(got) != 0 {
		t.Fatal("password installed without the feature", got)
	}
	f.noFeature = false
	f.applyUser(s, "with-feature", "issue-initial-credential", r.ExpectedUserRevision, f.fact(r, false), state.Applied)
}
