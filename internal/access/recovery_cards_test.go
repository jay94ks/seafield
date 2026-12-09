// SPDX-License-Identifier: Apache-2.0

package access

import (
	"bytes"
	"errors"
	"testing"
)

func card(id, serial string) Credential {
	return Credential{ID: id, Method: RecoveryCard, VerifierRef: "vault/builtin/system/credentials/recovery/" + id + "@1", Enabled: true, Recovery: &RecoveryState{Serial: serial, IssuedAt: 100}}
}

// cardUser is alice with a key and her first card, put in one change.
func cardCatalog(t *testing.T) Catalog {
	t.Helper()
	c := enrolled(t).WithCredentialRevisions().WithRecoveryCards()
	u := user("alice", false)
	u.Credentials = append(u.Credentials, card("card-1", "K7Q29MXA"))
	return put(t, c, "admin", u)
}

func cardOf(t *testing.T, c Catalog) Credential {
	t.Helper()
	v, ok := recoveryCardOf(mustUser(t, c, "alice"))
	if !ok {
		t.Fatal("no card")
	}
	return v
}

func TestRecoveryCardsNeedTheFeature(t *testing.T) {
	c := enrolled(t).WithCredentialRevisions()
	u := user("alice", false)
	u.Credentials = append(u.Credentials, card("card-1", "K7Q29MXA"))
	if _, err := c.PutUser("admin", 0, u); err == nil {
		t.Fatal("card accepted with the feature off")
	}
	if enrolled(t).WithRecoveryCards().RecoveryCards() {
		t.Fatal("cards on before credential revisions")
	}
	on := cardCatalog(t)
	raw, err := on.Encode()
	if err != nil {
		t.Fatal(err)
	}
	back, err := Decode(raw)
	if err != nil || !back.RecoveryCards() || cardOf(t, back).Recovery.Serial != "K7Q29MXA" {
		t.Fatalf("round trip: %v", err)
	}
	off, _ := enrolled(t).Encode()
	if bytes.Contains(off, []byte("Recovery")) {
		t.Fatalf("off catalog names recovery: %s", off)
	}
}

func TestRecoveryCardShapeRules(t *testing.T) {
	c := enrolled(t).WithCredentialRevisions().WithRecoveryCards()
	for name, change := range map[string]func(*User){
		"two cards": func(u *User) {
			u.Credentials = append(u.Credentials, card("card-1", "K7Q29MXA"), card("card-2", "K7Q29MXB"))
		},
		"card only": func(u *User) { u.Credentials = []Credential{card("card-1", "K7Q29MXA")} },
		"automation": func(u *User) {
			u.AutomationOnly = true
			u.Credentials = append(u.Credentials, card("card-1", "K7Q29MXA"))
		},
		"bad serial":     func(u *User) { u.Credentials = append(u.Credentials, card("card-1", "K7Q2")) },
		"state on a key": func(u *User) { u.Credentials[0].Recovery = &RecoveryState{Serial: "K7Q29MXA", IssuedAt: 1} },
		"card with scope": func(u *User) {
			v := card("card-1", "K7Q29MXA")
			v.Operations = []string{"x"}
			u.Credentials = append(u.Credentials, v)
		},
	} {
		u := user("alice", false)
		change(&u)
		if _, err := c.PutUser("admin", 0, u); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
}

func TestNoNewCardOnceAnAccountHasCredentials(t *testing.T) {
	c := enrolled(t).WithCredentialRevisions().WithRecoveryCards()
	c = put(t, c, "admin", user("alice", false))
	u := mustUser(t, c, "alice")
	u.Credentials = append(ownCredentials(u.Credentials), card("card-1", "K7Q29MXA"))
	rev := u.Revision
	u.Revision = 0
	if _, err := c.replaceUser(rev, u); !errors.Is(err, ErrDenied) {
		t.Fatalf("logged-in account got a card: %v", err)
	}

	c = cardCatalog(t)
	u = mustUser(t, c, "alice")
	rev = u.Revision
	u.Revision = 0
	u.Credentials = ownCredentials(u.Credentials)
	for i := range u.Credentials {
		if u.Credentials[i].Method == RecoveryCard {
			u.Credentials[i].Recovery.Failures = 0
			u.Credentials[i].Recovery.Serial = "AAAAAAAA"
		}
	}
	if _, err := c.replaceUser(rev, u); !errors.Is(err, ErrDenied) {
		t.Fatalf("card swapped by a plain change: %v", err)
	}
	// Suspending, lifting and an administrator's revoke stay plain changes.
	n, err := c.DisableCredential("admin", rev, CredentialDisable{User: "alice", Credential: "card-1"})
	c = must(t, n, err)
	if cardOf(t, c).Enabled {
		t.Fatal("card not disabled")
	}
}

func TestRecoveryAttemptCountsLocksAndReplaces(t *testing.T) {
	c := cardCatalog(t)
	keyRevision := mustUser(t, c, "alice").Credentials[0].Revision
	for i := 1; i <= 4; i++ {
		v := cardOf(t, c)
		n, err := c.RecoveryAttempt("alice", "card-1", v.Revision, false, nil)
		c = must(t, n, err)
		if got := cardOf(t, c).Recovery; int(got.Failures) != i || got.Locked != (i == 4) {
			t.Fatalf("after %d failures: %+v", i, got)
		}
	}
	if _, err := c.RecoveryAttempt("alice", "card-1", cardOf(t, c).Revision, false, nil); err == nil {
		t.Fatal("locked card answered")
	}
	if mustUser(t, c, "alice").Credentials[0].Revision != keyRevision {
		t.Fatal("a card failure touched the key")
	}

	c = cardCatalog(t)
	v := cardOf(t, c)
	if _, err := c.RecoveryAttempt("alice", "card-1", v.Revision-1, false, nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale answer counted: %v", err)
	}
	next := card("card-2", "Y58S5M9T")
	n, err := c.RecoveryAttempt("alice", "card-1", v.Revision, true, &next)
	c = must(t, n, err)
	if got := cardOf(t, c); got.ID != "card-2" || got.Recovery.Failures != 0 {
		t.Fatalf("not replaced: %+v", got)
	}
	again := card("card-3", "Y58S5M9V")
	if _, err := c.RecoveryAttempt("alice", "card-1", v.Revision, true, &again); err == nil {
		t.Fatal("old card used twice")
	}
}

func TestRootMajorityIssuesTheCardOnTheApprovalThatReachesIt(t *testing.T) {
	c := cardCatalog(t)
	for i := 0; i < 4; i++ {
		n, err := c.RecoveryAttempt("alice", "card-1", cardOf(t, c).Revision, false, nil)
		c = must(t, n, err)
	}
	voters := [][32]byte{key(11), key(12), key(13), key(14)}
	a := RecoveryApproval{User: "alice", Request: "req-1", At: 1000, Approver: key(11)}
	for i, approver := range voters[:2] {
		a.Approver, a.At = approver, int64(1000+i)
		if c.RecoveryApprovalWouldIssue(a, voters) {
			t.Fatalf("approval %d would issue", i+1)
		}
		n, outcome, err := c.RecoveryApprove(a, voters)
		if err != nil || outcome != RecoveryApprovalCounted {
			t.Fatalf("approval %d: %v %v", i+1, outcome, err)
		}
		c = n
	}
	// The same node twice does not count.
	a.Approver = key(12)
	if _, _, err := c.RecoveryApprove(a, voters); err == nil {
		t.Fatal("second approval from one node")
	}
	// A non-voter cannot approve.
	a.Approver = key(99)
	if _, _, err := c.RecoveryApprove(a, voters); err == nil {
		t.Fatal("non-voter approved")
	}
	// Third of four: majority. Without a card it is refused, with one it
	// replaces the locked card and closes the request.
	a.Approver = key(13)
	if !c.RecoveryApprovalWouldIssue(a, voters) {
		t.Fatal("third approval would not issue")
	}
	if _, _, err := c.RecoveryApprove(a, voters); !errors.Is(err, ErrConflict) {
		t.Fatalf("majority without a card: %v", err)
	}
	next := card("card-2", "Y58S5M9T")
	a.Next = &next
	n, outcome, err := c.RecoveryApprove(a, voters)
	if err != nil || outcome != RecoveryApprovalIssued {
		t.Fatalf("third approval: %v %v", outcome, err)
	}
	c = n
	if got := cardOf(t, c); got.ID != "card-2" || got.Recovery.Locked || mustUser(t, c, "alice").RecoveryRequest != nil {
		t.Fatalf("card not reissued: %+v", got)
	}
}

func TestRootRequestExpiresAndStaysOnePerAccount(t *testing.T) {
	c := cardCatalog(t)
	voters := [][32]byte{key(11), key(12), key(13)}
	n, _, err := c.RecoveryApprove(RecoveryApproval{User: "alice", Request: "req-1", At: 1000, Approver: key(11)}, voters)
	c = must(t, n, err)
	if _, _, err := c.RecoveryApprove(RecoveryApproval{User: "alice", Request: "req-2", At: 1001, Approver: key(12)}, voters); err == nil {
		t.Fatal("a second live request")
	}
	late := RecoveryApproval{User: "alice", Request: "req-1", At: 1000 + RecoveryRequestSeconds + 1, Approver: key(12)}
	if _, _, err := c.RecoveryApprove(late, voters); err == nil {
		t.Fatal("expired request counted")
	}
	// After it expires a new request starts over.
	fresh := RecoveryApproval{User: "alice", Request: "req-2", At: 1000 + RecoveryRequestSeconds + 1, Approver: key(12)}
	n, outcome, err := c.RecoveryApprove(fresh, voters)
	c = must(t, n, err)
	if r := mustUser(t, c, "alice").RecoveryRequest; outcome != RecoveryApprovalCounted || r.ID != "req-2" || len(r.Approvers) != 1 {
		t.Fatalf("restart: %+v", r)
	}
}

func TestRecoverySessionShape(t *testing.T) {
	c := cardCatalog(t)
	recover := []Scope{{Tenant: "*", Actions: []Action{Recover}}}
	s, issuer, _ := signedSession(c, "alice", "card-1", recover)
	u := mustUser(t, c, "alice")
	s.AccountRevision = c.AuthRevision(u)
	s.CredentialRevision = c.SessionCredentialRevision(cardOf(t, c))
	if c.VerifySession(resign(s), key(1), issuer, 150) != nil {
		t.Fatal("recovery session refused")
	}
	wide := s
	wide.Scopes = []Scope{{Tenant: "*", Actions: []Action{Read}}}
	if c.VerifySession(resign(wide), key(1), issuer, 150) == nil {
		t.Fatal("card opened an ordinary session")
	}
	long := s
	long.ExpiresAt = long.IssuedAt + RecoverySessionSeconds + 1
	if c.VerifySession(resign(long), key(1), issuer, 150) == nil {
		t.Fatal("recovery session too long")
	}
	key, _ := revisionSession(t, c, "alice", "key")
	key.Scopes = recover
	if c.VerifySession(resign(key), key.Cluster, issuer, 150) == nil {
		t.Fatal("a key opened a recovery session")
	}
}

func TestRecoverySessionManagesOnlyItsOwnCredentials(t *testing.T) {
	c := cardCatalog(t)
	s, issuer, _ := signedSession(c, "alice", "card-1", []Scope{{Tenant: "*", Actions: []Action{Recover}}})
	s.AccountRevision = c.AuthRevision(mustUser(t, c, "alice"))
	s.CredentialRevision = c.SessionCredentialRevision(cardOf(t, c))
	s = resign(s)
	if c.AuthorizeCredentialManagement(s, key(1), issuer, 150, "alice") != nil {
		t.Fatal("recovery session cannot manage its own credentials")
	}
	if c.AuthorizeCredentialManagement(s, key(1), issuer, 150, "admin") == nil {
		t.Fatal("recovery session managed another account")
	}
	if c.AuthorizeSession(s, key(1), issuer, 150, "", ManageCluster, "") == nil || c.AuthorizeSession(s, key(1), issuer, 150, "default", Read, "") == nil {
		t.Fatal("recovery session reached beyond credentials")
	}
}

func TestRecoveredPasswordReplacesTheLostOne(t *testing.T) {
	c := cardCatalog(t)
	u := mustUser(t, c, "alice")
	pw := Credential{ID: "password-2", Method: Password, VerifierRef: "private-backend-reference", Enabled: true}
	if _, err := enrolled(t).InstallRecoveredPassword("alice", u.Revision, pw); err == nil {
		t.Fatal("recovered password without the feature")
	}
	token := pw
	token.Method, token.OneTime = Token, true
	if _, err := c.InstallRecoveredPassword("alice", u.Revision, token); err == nil {
		t.Fatal("recovery installed a token")
	}
	n, err := c.InstallRecoveredPassword("alice", u.Revision, pw)
	if err != nil {
		t.Fatal(err)
	}
	second := pw
	second.ID = "password-3"
	if n, err = n.InstallRecoveredPassword("alice", mustUser(t, n, "alice").Revision, second); err != nil {
		t.Fatal(err)
	}
	enabled := 0
	for _, v := range mustUser(t, n, "alice").Credentials {
		if v.Method == Password && v.Enabled {
			enabled++
			if v.ID != "password-3" {
				t.Fatal("the lost password stayed on", v.ID)
			}
		}
	}
	if enabled != 1 {
		t.Fatal("enabled passwords", enabled)
	}
	// The recovery session turns off a lost method, never the card or the
	// last key or password.
	after := mustUser(t, n, "alice")
	if _, err = n.DisableRecoveredCredential("alice", after.Revision, CredentialDisable{User: "alice", Credential: "card-1"}); err == nil {
		t.Fatal("recovery turned the card off")
	}
	if _, err = n.DisableRecoveredCredential("alice", after.Revision, CredentialDisable{User: "admin", Credential: "key"}); err == nil {
		t.Fatal("recovery reached another account")
	}
	if n, err = n.DisableRecoveredCredential("alice", after.Revision, CredentialDisable{User: "alice", Credential: "key"}); err != nil {
		t.Fatal(err)
	}
	if _, err = n.DisableRecoveredCredential("alice", mustUser(t, n, "alice").Revision, CredentialDisable{User: "alice", Credential: "password-3"}); err == nil {
		t.Fatal("recovery left no key or password")
	}
}

func TestFirstCardComesOnlyWithTheFirstKeyOrPassword(t *testing.T) {
	// The switch marks accounts that already have a key: root approval only.
	c := put(t, enrolled(t).WithCredentialRevisions(), "admin", user("alice", false)).WithRecoveryCards()
	if !mustUser(t, c, "alice").PrimarySeen || c.FirstCardAllowed("admin", "alice") == nil {
		t.Fatal("an account from before the feature may get a first card")
	}
	// bob was invited with a token: his first password brings the card.
	c = put(t, c, "admin", User{ID: "bob", Username: "bob", Enabled: true})
	token := Credential{ID: "invite", Method: Token, VerifierRef: "vault/system/system/credentials/initial/invite@1", Enabled: true, OneTime: true}
	c = ok2(t)(c.InstallInitialCredential("admin", "bob", mustUser(t, c, "bob").Revision, token, nil))
	if mustUser(t, c, "bob").PrimarySeen || c.FirstCardAllowed("bob", "bob") != nil || c.FirstCardAllowed("admin", "bob") != nil || c.FirstCardAllowed("alice", "bob") == nil {
		t.Fatal("the token counted, or the wrong actor may ask")
	}
	first := card("card-b1", "K7Q29MXB")
	password := Credential{ID: "password", Method: Password, VerifierRef: "vault/system/system/credentials/initial/bob@1", Enabled: true}
	tokenAsCard := token
	if _, err := c.InstallInitialCredential("admin", "bob", mustUser(t, c, "bob").Revision, Credential{ID: "token-2", Method: Token, VerifierRef: token.VerifierRef, Enabled: true, OneTime: true}, &first); err == nil {
		t.Fatal("a card came with a token")
	}
	if _, err := c.InstallInitialCredential("admin", "bob", mustUser(t, c, "bob").Revision, password, &tokenAsCard); err == nil {
		t.Fatal("a non-card went in as the card")
	}
	before := c
	c = ok2(t)(c.InstallInitialCredential("admin", "bob", mustUser(t, c, "bob").Revision, password, &first))
	bob := mustUser(t, c, "bob")
	if !bob.PrimarySeen || len(c.NewRecoveryCards(before)) != 1 || c.NewRecoveryCards(before)[0].Card.ID != "card-b1" || len(c.NewRecoveryCards(c)) != 0 {
		t.Fatal("first card not installed with the password", bob)
	}
	// Turning every lasting method off and adding a new key brings no card.
	c = ok2(t)(c.DisableCredential("admin", bob.Revision, CredentialDisable{User: "bob", Credential: "password"}))
	c = put(t, c, "admin", User{ID: "carol", Username: "carol", Enabled: true})
	again := card("card-b2", "K7Q29MXC")
	add := CredentialAddition{User: "bob", Credential: CredentialKey{ID: "key", Method: PrivateKey, PublicKey: key(66)}, RecoveryCard: &again}
	if _, err := c.AddCredential("admin", key(1), mustUser(t, c, "bob").Revision, add); err == nil {
		t.Fatal("a second card through a new key")
	}
	// carol's first key brings her card; an automation account never has one.
	add.User = "carol"
	c = ok2(t)(c.AddCredential("admin", key(1), mustUser(t, c, "carol").Revision, add))
	if _, ok := recoveryCardOf(mustUser(t, c, "carol")); !ok {
		t.Fatal("first key without its card")
	}
	c = put(t, c, "admin", User{ID: "robot", Username: "robot", Enabled: true, AutomationOnly: true})
	add.User = "robot"
	if c.FirstCardAllowed("admin", "robot") == nil {
		t.Fatal("automation account may get a card")
	}
	if _, err := c.AddCredential("admin", key(1), mustUser(t, c, "robot").Revision, add); err == nil {
		t.Fatal("automation account got a card")
	}
	raw, err := c.Encode()
	if err != nil {
		t.Fatal(err)
	}
	restored, err := Decode(raw)
	if err != nil || !mustUser(t, restored, "carol").PrimarySeen {
		t.Fatal("PrimarySeen not stored", err)
	}
}

func ok2(t *testing.T) func(Catalog, error) Catalog {
	return func(c Catalog, err error) Catalog {
		t.Helper()
		return must(t, c, err)
	}
}

func TestPublicCardShowsOnlyTheSerialPrefix(t *testing.T) {
	row := PublicUserOf(mustUser(t, cardCatalog(t), "alice"))
	for _, v := range row.Credentials {
		if v.Method == RecoveryCard {
			if v.Recovery == nil || v.Recovery.SerialPrefix != "K7Q2" || v.Recovery.IssuedAt != 100 {
				t.Fatal("public card state", v.Recovery)
			}
			return
		}
	}
	t.Fatal("no public card line")
}
