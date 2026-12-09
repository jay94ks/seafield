// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"github.com/jay94ks/seafield/internal/identity"
	"net/http/cookiejar"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/web/sfc"
)

// cardOf reads a card view the way the browser keeps it in memory.
func cardOf(t *testing.T, v any) (string, []int) {
	t.Helper()
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("no card: %v", v)
	}
	raw := m["values"].([]any)
	if len(raw) != 100 || len(m["serial"].(string)) != 8 || m["issuedAt"] == "" {
		t.Fatalf("card view: %v", m)
	}
	values := make([]int, len(raw))
	for i, x := range raw {
		values[i] = int(x.(float64))
	}
	return m["serial"].(string), values
}

// An invited account gets its first card with its first key; the card then
// opens a recovery login that sets a new password and nothing else, and
// four wrong answers lock it for good.
func TestFakeRecoveryCard(t *testing.T) {
	f, _ := newFakeFixture(t)
	n := 0
	op := func() string { n++; return fmt.Sprintf("2b3c4d5e-0000-4000-8000-%012d", n) }
	_, out := f.do("POST", "/api/v1/auth/credential/challenge", map[string]any{"username": "admin", "method": "password"})
	if code, out := f.do("POST", "/api/v1/auth/credential/login", map[string]any{"ticketId": out["ticketId"], "secret": "admin"}); code != 200 {
		t.Fatalf("admin login: %d %v", code, out)
	}
	code, out := f.do("POST", "/api/v1/ops", map[string]any{"opId": op(), "action": sfc.ActionPutUser, "principal": "u-admin", "expected": 0,
		"payload": map[string]any{"ID": "u-carol", "Username": "carol", "Enabled": true}})
	if opState(t, code, out) != "applied" {
		t.Fatalf("put-user: %d %v", code, out)
	}
	_, out = f.do("POST", "/api/v1/users/carol/invites", map[string]any{"opId": op(), "expires": "24h"})
	link := out["link"].(string)
	secret := link[strings.Index(link, "#")+1:]
	admin := f.hc.Jar
	anon, _ := cookiejar.New(nil)
	f.hc.Jar = anon

	// the invitation: the first key comes with the first card
	priv := ed25519.NewKeyFromSeed(make([]byte, 32))
	pub := [32]byte(priv.Public().(ed25519.PublicKey))
	code, opened := f.do("POST", "/api/v1/login/invite/open", map[string]any{"username": "carol", "code": secret})
	if code != 200 {
		t.Fatalf("open: %d %v", code, opened)
	}
	serial, values := cardOf(t, opened["card"])
	cluster, _ := hex.DecodeString(opened["clusterId"].(string))
	var challenge [32]byte
	add := access.CredentialAddition{User: "u-carol", Credential: access.CredentialKey{ID: "web-1", Method: access.PrivateKey, PublicKey: pub}, Challenge: challenge}
	proof := ed25519.Sign(priv, access.CredentialAdditionBytes([32]byte(cluster), uint64(opened["accountRevision"].(float64)), add))
	if code, out := f.do("POST", "/api/v1/login/invite/finish", map[string]any{"ticket": opened["ticket"], "credential": map[string]any{"id": "web-1", "publicKey": hex.EncodeToString(pub[:])},
		"challenge": hex.EncodeToString(challenge[:]), "proof": base64.StdEncoding.EncodeToString(proof)}); code != 200 {
		t.Fatalf("finish: %d %v", code, out)
	}
	f.hc.Jar = admin
	_, u := f.do("GET", "/api/v1/users/carol", nil)
	var card map[string]any
	for _, x := range u["credentials"].([]any) {
		if c := x.(map[string]any); c["method"] == "recovery-card" {
			card = c
		}
	}
	if card == nil || u["primarySeen"] != true {
		t.Fatalf("card line: %v", u)
	}
	// a second first card is never given
	if code, out := f.do("POST", "/api/v1/users/carol/recovery-card", nil); code != 403 || errCode(out) != "denied" {
		t.Fatalf("second first card: %d %v", code, out)
	}
	f.hc.Jar = anon

	ask := func(user string) (string, []int) {
		t.Helper()
		code, out := f.do("POST", "/api/v1/auth/recovery/challenge", map[string]any{"username": user})
		if code != 200 {
			t.Fatalf("challenge %s: %d %v", user, code, out)
		}
		var cells []int
		for _, x := range out["cells"].([]any) {
			cells = append(cells, int(x.(float64)))
		}
		if len(cells) != 10 {
			t.Fatalf("cells: %v", out)
		}
		return out["ticketId"].(string), cells
	}
	answer := func(values []int, cells []int, wrong bool) []int {
		a := make([]int, len(cells))
		for i, c := range cells {
			a[i] = values[c]
		}
		if wrong {
			a[0] ^= 1
		}
		return a
	}
	if code, out := f.do("POST", "/api/v1/auth/recovery/challenge", map[string]any{"username": "nobody"}); code != 403 || errCode(out) != "denied" {
		t.Fatalf("unknown account: %d %v", code, out)
	}
	// a wrong serial is not counted
	id, cells := ask("carol")
	if code, out := f.do("POST", "/api/v1/auth/recovery/answer", map[string]any{"ticketId": id, "serial": "ZZZZZZZZ", "answers": answer(values, cells, false)}); code != 403 || errCode(out) != "denied" {
		t.Fatalf("wrong serial: %d %v", code, out)
	}
	// the ticket was used
	if code, out := f.do("POST", "/api/v1/auth/recovery/answer", map[string]any{"ticketId": id, "serial": serial, "answers": answer(values, cells, false)}); code != 401 || errCode(out) != "ticket-expired" {
		t.Fatalf("ticket reuse: %d %v", code, out)
	}
	id, again := ask("carol")
	if fmt.Sprint(again) != fmt.Sprint(cells) {
		t.Fatalf("the question changed: %v %v", cells, again)
	}
	if code, out := f.do("POST", "/api/v1/auth/recovery/answer", map[string]any{"ticketId": id, "serial": serial, "answers": answer(values, cells, true)}); code != 200 || out["matched"] != false || out["left"] != float64(3) {
		t.Fatalf("wrong answer: %d %v", code, out)
	}
	if code, _ := f.do("GET", "/api/v1/auth/session", nil); code != 401 {
		t.Fatalf("a wrong answer opened a login: %d", code)
	}
	id, cells = ask("carol")
	code, out = f.do("POST", "/api/v1/auth/recovery/answer", map[string]any{"ticketId": id, "serial": serial, "answers": answer(values, cells, false)})
	if code != 200 || out["matched"] != true {
		t.Fatalf("right answer: %d %v", code, out)
	}
	newSerial, newValues := cardOf(t, out["card"])
	if newSerial == serial {
		t.Fatal("the card was not replaced")
	}

	// the recovery login
	code, out = f.do("GET", "/api/v1/auth/session", nil)
	if code != 200 || out["method"] != "recovery" {
		t.Fatalf("recovery session: %d %v", code, out)
	}
	for _, c := range []struct{ method, path string }{{"GET", "/api/v1/users"}, {"GET", "/api/v1/tenants"}, {"POST", "/api/v1/me/recovery-card"}} {
		if code, out := f.do(c.method, c.path, nil); code != 403 || errCode(out) != "recovery-only" {
			t.Fatalf("%s %s: %d %v", c.method, c.path, code, out)
		}
	}
	if code, out := f.do("POST", "/api/v1/ops", map[string]any{"opId": op(), "action": sfc.ActionPutUser, "principal": "u-carol", "expected": 0, "payload": map[string]any{"ID": "u-x", "Username": "x", "Enabled": true}}); code != 403 || errCode(out) != "recovery-only" {
		t.Fatalf("other action: %d %v", code, out)
	}
	if code, out := f.do("POST", "/api/v1/auth/credential/challenge", map[string]any{"method": "password", "extend": true}); code != 403 || errCode(out) != "recovery-only" {
		t.Fatalf("extend: %d %v", code, out)
	}
	_, me := f.do("GET", "/api/v1/me/credentials", nil)
	code, out = f.do("POST", "/api/v1/auth/recovery/password", map[string]any{"opId": op(), "expected": me["accountRevision"], "password": "new-pw"})
	if opState(t, code, out) != "applied" || !strings.HasPrefix(out["credential"].(string), "password-") {
		t.Fatalf("new password: %d %v", code, out)
	}
	// turn off the lost key
	_, me = f.do("GET", "/api/v1/me/credentials", nil)
	code, out = f.do("POST", "/api/v1/ops", map[string]any{"opId": op(), "action": sfc.ActionDisableCredential, "principal": "u-carol", "expected": me["accountRevision"],
		"payload": map[string]any{"User": "u-carol", "Credential": "web-1"}})
	if opState(t, code, out) != "applied" {
		t.Fatalf("turn off the lost key: %d %v", code, out)
	}
	f.do("POST", "/api/v1/auth/logout", nil)
	// the new password logs in
	_, out = f.do("POST", "/api/v1/auth/credential/challenge", map[string]any{"username": "carol", "method": "password"})
	if code, out := f.do("POST", "/api/v1/auth/credential/login", map[string]any{"ticketId": out["ticketId"], "secret": "new-pw"}); code != 200 || out["method"] != "password" {
		t.Fatalf("new password login: %d %v", code, out)
	}
	f.do("POST", "/api/v1/auth/logout", nil)

	// four wrong answers lock the new card for good
	for want := 3; want >= 0; want-- {
		id, cells := ask("carol")
		code, out := f.do("POST", "/api/v1/auth/recovery/answer", map[string]any{"ticketId": id, "serial": newSerial, "answers": answer(newValues, cells, true)})
		if code != 200 || out["left"] != float64(want) {
			t.Fatalf("wrong answer (left %d): %d %v", want, code, out)
		}
	}
	if code, out := f.do("POST", "/api/v1/auth/recovery/challenge", map[string]any{"username": "carol"}); code != 403 || errCode(out) != "denied" {
		t.Fatalf("locked card: %d %v", code, out)
	}
}

// On real sfcd: an administrator's first card for a new account comes with
// its first key; the card opens a recovery session whose new password goes
// through initial-credential-stage and issue-initial-credential, and the
// recovery login is refused everything else.
func TestRealServerRecoveryCard(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	f, c := newRealFixture(t, ctx, 1)
	op := realOpID()
	carol, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	c.Change(0, "carol", "put-user", 0, access.User{ID: "u-carol", Username: "carol", Enabled: true})
	if code, out := keyLogin(f, "admin", c.Admin.Private); code != 200 {
		t.Fatalf("admin login: %d %v", code, out)
	}
	code, out := f.do("POST", "/api/v1/users/carol/recovery-card", nil)
	if code != 200 {
		t.Fatalf("first card: %d %v", code, out)
	}
	serial, values := cardOf(t, out["card"])
	line := out["credential"]
	_, u := f.do("GET", "/api/v1/users/carol", nil)
	code, out = f.do("POST", "/api/v1/ops", map[string]any{"opId": op(), "action": sfc.ActionAddCredential, "principal": "u-admin", "expected": u["accountRevision"],
		"payload": map[string]any{"User": "u-carol", "Credential": map[string]any{"ID": "key", "Method": "private-key", "PublicKey": carol.Public}, "RecoveryCard": line}})
	if opState(t, code, out) != "applied" {
		t.Fatalf("first key with its card: %d %v", code, out)
	}
	f.do("POST", "/api/v1/auth/logout", nil)

	code, out = f.do("POST", "/api/v1/auth/recovery/challenge", map[string]any{"username": "carol"})
	if code != 200 {
		t.Fatalf("challenge: %d %v", code, out)
	}
	var answers []int
	for _, x := range out["cells"].([]any) {
		answers = append(answers, values[int(x.(float64))])
	}
	code, out = f.do("POST", "/api/v1/auth/recovery/answer", map[string]any{"ticketId": out["ticketId"], "serial": serial, "answers": answers})
	if code != 200 || out["matched"] != true {
		t.Fatalf("answer: %d %v", code, out)
	}
	cardOf(t, out["card"])
	if code, out := f.do("GET", "/api/v1/auth/session", nil); code != 200 || out["method"] != "recovery" {
		t.Fatalf("recovery session: %d %v", code, out)
	}
	if code, out := f.do("GET", "/api/v1/users", nil); code != 403 || errCode(out) != "recovery-only" {
		t.Fatalf("users: %d %v", code, out)
	}
	_, me := f.do("GET", "/api/v1/me/credentials", nil)
	code, out = f.do("POST", "/api/v1/auth/recovery/password", map[string]any{"opId": op(), "expected": me["accountRevision"], "password": "carol-new-pw-1"})
	if opState(t, code, out) != "applied" {
		t.Fatalf("new password under the recovery session: %d %v", code, out)
	}
	f.do("POST", "/api/v1/auth/logout", nil)
	_, out = f.do("POST", "/api/v1/auth/credential/challenge", map[string]any{"username": "carol", "method": "password"})
	if code, out := f.do("POST", "/api/v1/auth/credential/login", map[string]any{"ticketId": out["ticketId"], "secret": "carol-new-pw-1"}); code != 200 {
		t.Fatalf("new password login: %d %v", code, out)
	}
}
