// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/web/store"
)

func TestFakeCompatPasswords(t *testing.T) {
	f, fake := newFakeFixture(t)
	_, out := f.do("POST", "/api/v1/auth/credential/challenge", map[string]any{"username": "alice", "method": "password"})
	f.do("POST", "/api/v1/auth/credential/login", map[string]any{"ticketId": out["ticketId"], "secret": "alice"})
	path := "/api/v1/me/compat-passwords"
	me := func() map[string]any {
		t.Helper()
		code, out := f.do("GET", "/api/v1/me/credentials", nil)
		if code != 200 {
			t.Fatalf("me: %d %v", code, out)
		}
		return out
	}
	compat := func(m map[string]any) []map[string]any {
		var rows []map[string]any
		for _, c := range m["credentials"].([]any) {
			if c := c.(map[string]any); c["method"] == "compat-password" {
				rows = append(rows, c)
			}
		}
		return rows
	}
	m := me()
	rev := m["accountRevision"]

	// shape refusals: nothing is sent
	for _, c := range []struct {
		body map[string]any
		code int
	}{
		{map[string]any{"opId": newOpID(), "expected": rev, "purposes": []string{"ftp"}, "password": "secret-1"}, 400},
		{map[string]any{"opId": newOpID(), "expected": rev, "purposes": []string{"*", "s3"}, "password": "secret-1"}, 400},
		{map[string]any{"opId": newOpID(), "expected": rev, "purposes": []string{"s3"}, "password": "secret-1", "generate": true}, 400},
		{map[string]any{"opId": newOpID(), "expected": rev, "purposes": []string{"s3"}, "tenants": []string{"shop"}, "cluster": true, "password": "secret-1"}, 400},
		{map[string]any{"opId": newOpID(), "expected": rev, "purposes": []string{"s3"}, "expiresIn": 10, "password": "secret-1"}, 400},
		{map[string]any{"opId": newOpID(), "expected": rev, "purposes": []string{"s3"}, "password": "short"}, 422},
		{map[string]any{"opId": newOpID(), "expected": rev, "purposes": []string{"s3"}, "password": "sfr_abcdef"}, 422},
		{map[string]any{"opId": newOpID(), "expected": rev, "purposes": []string{"registry"}, "password": "alice"}, 422},
		{map[string]any{"opId": newOpID(), "expected": 999, "purposes": []string{"registry"}, "password": "secret-1"}, 409},
	} {
		if code, out := f.do("POST", path, c.body); code != c.code {
			t.Fatalf("%v: %d %v", c.body, code, out)
		}
	}
	if _, ok := fake.CompatPassword("alice", "registry"); ok {
		t.Fatal("a refused request stored a password")
	}

	code, out := f.do("POST", path, map[string]any{"opId": newOpID(), "expected": rev, "purposes": []string{"registry"}, "password": "alice-pw"})
	if opState(t, code, out) != "applied" || out["credential"] != "compat-registry" || out["password"] != nil {
		t.Fatalf("set: %d %v", code, out)
	}
	if p, _ := fake.CompatPassword("alice", "registry"); p != "alice-pw" {
		t.Fatalf("registry password: %q", p)
	}
	rows := compat(me())
	if len(rows) != 1 || rows[0]["id"] != "compat-registry" || rows[0]["tenants"] == nil || rows[0]["readOnly"] != nil {
		t.Fatalf("rows: %v", rows)
	}

	// generated: shown in this reply only
	m = me()
	id := newOpID()
	body := map[string]any{"opId": id, "expected": m["accountRevision"], "purposes": []string{"s3"}, "tenants": []string{"shop"}, "readOnly": true, "expiresIn": 86400, "generate": true}
	code, out = f.do("POST", path, body)
	pw, _ := out["password"].(string)
	if opState(t, code, out) != "applied" || out["credential"] != "compat-s3" || len(pw) < 6 {
		t.Fatalf("generate: %d %v", code, out)
	}
	if p, _ := fake.CompatPassword("alice", "s3"); p != pw {
		t.Fatal("generated password differs from the stored one")
	}
	if code, out = f.do("POST", path, body); code != 200 || out["password"] != nil {
		t.Fatalf("resend shows the password again: %d %v", code, out)
	}
	rows = compat(me())
	if len(rows) != 2 || rows[1]["readOnly"] != true || rows[1]["expiresAt"] == nil || len(rows[1]["tenants"].([]any)) != 1 {
		t.Fatalf("rows: %v", rows)
	}

	// a new registry password replaces the same credential; * would cover two
	m = me()
	code, out = f.do("POST", path, map[string]any{"opId": newOpID(), "expected": m["accountRevision"], "purposes": []string{"registry"}, "password": "alice-pw2"})
	if opState(t, code, out) != "applied" || out["credential"] != "compat-registry" {
		t.Fatalf("replace: %d %v", code, out)
	}
	if p, _ := fake.CompatPassword("alice", "registry"); p != "alice-pw2" {
		t.Fatalf("replaced password: %q", p)
	}
	m = me()
	if code, out := f.do("POST", path, map[string]any{"opId": newOpID(), "expected": m["accountRevision"], "purposes": []string{"*"}, "password": "alice-pw3"}); code != 409 || out["error"].(map[string]any)["code"] != "compat-overlap" {
		t.Fatalf("overlap: %d %v", code, out)
	}

	// removal is an ordinary change
	code, out = f.do("POST", "/api/v1/ops", map[string]any{"opId": newOpID(), "action": sfc.ActionDeleteCompatCredential, "principal": m["id"], "expected": m["accountRevision"],
		"payload": map[string]any{"User": m["id"], "Credential": "compat-s3"}})
	if opState(t, code, out) != "applied" {
		t.Fatalf("delete: %d %v", code, out)
	}
	if rows = compat(me()); len(rows) != 1 {
		t.Fatalf("after delete: %v", rows)
	}
	if _, ok := fake.CompatPassword("alice", "s3"); ok {
		t.Fatal("deleted password still works")
	}
}

// A real sfcd: the voter seals the compat password and set-compat-password
// installs it; delete-compat-credential removes it.
func TestRealServerCompatPassword(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	f, c := newRealFixture(t, ctx, 1)
	op := realOpID()
	if code, out := keyLogin(f, "admin", c.Admin.Private); code != 200 {
		t.Fatalf("admin login: %d %v", code, out)
	}
	_, me := f.do("GET", "/api/v1/me/credentials", nil)
	code, out := f.do("POST", "/api/v1/me/compat-passwords", map[string]any{"opId": op(), "expected": me["accountRevision"], "purposes": []string{"registry"}, "cluster": true, "generate": true})
	if opState(t, code, out) != "applied" || out["credential"] != "compat-registry" || out["password"] == nil {
		t.Fatalf("set: %d %v", code, out)
	}
	_, me = f.do("GET", "/api/v1/me/credentials", nil)
	var row map[string]any
	for _, cr := range me["credentials"].([]any) {
		if cr := cr.(map[string]any); cr["id"] == "compat-registry" {
			row = cr
		}
	}
	if row == nil || row["method"] != "compat-password" || row["cluster"] != true {
		t.Fatalf("row: %v", me)
	}
	code, out = f.do("POST", "/api/v1/ops", map[string]any{"opId": op(), "action": sfc.ActionDeleteCompatCredential, "principal": "u-admin", "expected": me["accountRevision"],
		"payload": map[string]any{"User": "u-admin", "Credential": "compat-registry"}})
	if opState(t, code, out) != "applied" {
		t.Fatalf("delete: %d %v", code, out)
	}
}

func TestFakeUserDeletePlan(t *testing.T) {
	f, _ := newFakeFixture(t)
	_, login := f.do("POST", "/api/v1/auth/credential/challenge", map[string]any{"username": "admin", "method": "password"})
	f.do("POST", "/api/v1/auth/credential/login", map[string]any{"ticketId": login["ticketId"], "secret": "admin"})
	code, out := f.do("GET", "/api/v1/users/alice/delete-plan", nil)
	if code != 200 || out["code"] != "USER_ENABLED" || out["user"] != "u-alice" || out["maxTombstones"].(float64) != 4096 || out["leftovers"].(map[string]any)["total"].(float64) != 0 {
		t.Fatalf("plan: %d %v", code, out)
	}
	if code, _ := f.do("GET", "/api/v1/users/nobody/delete-plan", nil); code != 404 {
		t.Fatalf("unknown: %d", code)
	}
}

// sfcd's refusal reason reaches the op (FEATURE_UNAVAILABLE).
func TestSettleSubmitRefusal(t *testing.T) {
	o := &store.Op{}
	settleSubmit(o, sfc.Result{}, &sfc.Error{Code: sfc.CodeInvalid, Method: "submit", Refusal: "FEATURE_UNAVAILABLE"}, time.Now())
	if o.State != store.OpRejected || o.ErrorCode != "invalid" || o.Refusal != "FEATURE_UNAVAILABLE" || viewOp(o).Refusal != "FEATURE_UNAVAILABLE" {
		t.Fatalf("op: %+v", o)
	}
}

func TestFakeAccessPolicy(t *testing.T) {
	f, _ := newFakeFixture(t)
	_, login := f.do("POST", "/api/v1/auth/credential/challenge", map[string]any{"username": "admin", "method": "password"})
	f.do("POST", "/api/v1/auth/credential/login", map[string]any{"ticketId": login["ticketId"], "secret": "admin"})
	_, sess := f.do("GET", "/api/v1/auth/session", nil)
	uid := sess["user"].(map[string]any)["id"]
	code, out := f.do("GET", "/api/v1/system/access-policy", nil)
	eff := out["effective"].(map[string]any)
	if code != 200 || out["supported"] != true || out["revision"].(float64) != 0 || out["accessTokenSeconds"].(float64) != 0 || eff["accessTokenSeconds"].(float64) != 3600 || eff["refreshTokenSeconds"].(float64) != 86400 {
		t.Fatalf("defaults: %d %v", code, out)
	}
	code, out = f.do("POST", "/api/v1/ops", map[string]any{"opId": newOpID(), "action": sfc.ActionSetAccessPolicy, "principal": uid, "expected": 0,
		"payload": map[string]any{"access_token_seconds": 600}})
	if opState(t, code, out) != "applied" {
		t.Fatalf("set: %d %v", code, out)
	}
	_, out = f.do("GET", "/api/v1/system/access-policy", nil)
	if out["accessTokenSeconds"].(float64) != 600 || out["effective"].(map[string]any)["accessTokenSeconds"].(float64) != 600 || out["revision"].(float64) == 0 {
		t.Fatalf("after: %v", out)
	}
	// a refresh shorter than the access token is refused
	code, out = f.do("POST", "/api/v1/ops", map[string]any{"opId": newOpID(), "action": sfc.ActionSetAccessPolicy, "principal": uid, "expected": out["revision"],
		"payload": map[string]any{"access_token_seconds": 86400, "refresh_token_seconds": 3600}})
	if opState(t, code, out) == "applied" {
		t.Fatalf("invalid pair applied: %d %v", code, out)
	}
}
