// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/credentials"
	"github.com/jay94ks/seafield/internal/web/sfc"
)

func TestFakeCompatTokens(t *testing.T) {
	f, fake := newFakeFixture(t)
	login := func(name string) {
		t.Helper()
		_, out := f.do("POST", "/api/v1/auth/credential/challenge", map[string]any{"username": name, "method": "password"})
		if code, out := f.do("POST", "/api/v1/auth/credential/login", map[string]any{"ticketId": out["ticketId"], "secret": name}); code != 200 {
			t.Fatalf("login %s: %d %v", name, code, out)
		}
	}
	tokens := func(path string) (map[string]any, []map[string]any) {
		t.Helper()
		code, out := f.do("GET", path, nil)
		if code != 200 {
			t.Fatalf("%s: %d %v", path, code, out)
		}
		var rows []map[string]any
		for _, c := range out["credentials"].([]any) {
			if c := c.(map[string]any); c["method"] == "compat-token" {
				rows = append(rows, c)
			}
		}
		return out, rows
	}

	// an administrator makes one for alice: tenants or cluster required
	login("admin")
	u, _ := tokens("/api/v1/users/alice")
	path := "/api/v1/users/alice/compat-tokens"
	if code, out := f.do("POST", path, map[string]any{"opId": newOpID(), "expected": u["accountRevision"], "purposes": []string{"registry"}}); code != 400 {
		t.Fatalf("no scope: %d %v", code, out)
	}
	if code, out := f.do("POST", path, map[string]any{"opId": newOpID(), "expected": u["accountRevision"], "purposes": []string{"registry"}, "cluster": true}); opState(t, code, out) == "applied" {
		t.Fatalf("cluster scope for an ordinary account: %d %v", code, out)
	}
	u, _ = tokens("/api/v1/users/alice")
	code, out := f.do("POST", path, map[string]any{"opId": newOpID(), "expected": u["accountRevision"], "purposes": []string{"registry"}, "tenants": []string{"shop"}, "label": "ci"})
	token, _ := out["token"].(string)
	if opState(t, code, out) != "applied" || out["credential"] != "compat-token-1" || !strings.HasPrefix(token, credentials.CompatTokenPrefix) {
		t.Fatalf("admin add: %d %v", code, out)
	}
	if d, _ := credentials.CompatTokenDigest([]byte(token)); d == "" {
		t.Fatal("token shape")
	} else if got, _ := fake.CompatTokenDigest("alice", "compat-token-1"); got != d {
		t.Fatal("the digest sfcd holds is not the shown token's")
	}
	_, rows := tokens("/api/v1/users/alice")
	if len(rows) != 1 || rows[0]["tokenFormat"] != "bearer" || rows[0]["tokenDigest"] != nil || rows[0]["label"] != "ci" {
		t.Fatalf("admin view: %v", rows)
	}

	// alice makes her own: tenants default to hers, shown once
	login("alice")
	path = "/api/v1/me/compat-tokens"
	m, _ := tokens("/api/v1/me/credentials")
	for _, body := range []map[string]any{
		{"opId": newOpID(), "expected": m["accountRevision"], "purposes": []string{"ftp"}},
		{"opId": newOpID(), "expected": m["accountRevision"], "purposes": []string{"s3"}, "format": "jwt"},
		{"opId": newOpID(), "expected": m["accountRevision"], "purposes": []string{"s3"}, "expiresIn": 5},
	} {
		if code, out := f.do("POST", path, body); code != 400 {
			t.Fatalf("%v: %d %v", body, code, out)
		}
	}
	if code, out := f.do("POST", path, map[string]any{"opId": newOpID(), "expected": 999, "purposes": []string{"s3"}}); code != 409 {
		t.Fatalf("stale: %d %v", code, out)
	}
	body := map[string]any{"opId": newOpID(), "expected": m["accountRevision"], "purposes": []string{"registry", "s3"}, "readOnly": true, "expiresIn": 86400}
	code, out = f.do("POST", path, body)
	if opState(t, code, out) != "applied" || out["credential"] != "compat-token-2" || out["token"] == nil || out["token"] == token {
		t.Fatalf("own add: %d %v", code, out)
	}
	if code, out = f.do("POST", path, body); code != 200 || out["token"] != nil {
		t.Fatalf("resend shows the token again: %d %v", code, out)
	}
	m, rows = tokens("/api/v1/me/credentials")
	if len(rows) != 2 || rows[1]["readOnly"] != true || rows[1]["expiresAt"] == nil || rows[1]["tenants"] == nil {
		t.Fatalf("own view: %v", rows)
	}

	// a pair: the shown token is its refresh
	code, out = f.do("POST", path, map[string]any{"opId": newOpID(), "expected": m["accountRevision"], "purposes": []string{"registry"}, "format": "pair"})
	if opState(t, code, out) != "applied" || out["credential"] != "compat-token-3" || out["token"] == nil {
		t.Fatalf("pair: %d %v", code, out)
	}
	m, rows = tokens("/api/v1/me/credentials")
	if len(rows) != 3 || rows[2]["tokenFormat"] != "pair" || rows[2]["previousDigest"] != nil {
		t.Fatalf("pair view: %v", rows)
	}

	// revoking is delete-compat-credential
	code, out = f.do("POST", "/api/v1/ops", map[string]any{"opId": newOpID(), "action": sfc.ActionDeleteCompatCredential, "principal": m["id"], "expected": m["accountRevision"],
		"payload": map[string]any{"User": m["id"], "Credential": "compat-token-1"}})
	if opState(t, code, out) != "applied" {
		t.Fatalf("delete: %d %v", code, out)
	}
	if _, ok := fake.CompatTokenDigest("alice", "compat-token-1"); ok {
		t.Fatal("revoked token still held")
	}
}

// A real sfcd takes add-compat-token with the digest the web made.
func TestRealServerCompatToken(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	f, c := newRealFixture(t, ctx, 1)
	op := realOpID()
	if code, out := keyLogin(f, "admin", c.Admin.Private); code != 200 {
		t.Fatalf("admin login: %d %v", code, out)
	}
	_, me := f.do("GET", "/api/v1/me/credentials", nil)
	code, out := f.do("POST", "/api/v1/me/compat-tokens", map[string]any{"opId": op(), "expected": me["accountRevision"], "purposes": []string{"registry"}, "cluster": true})
	if opState(t, code, out) != "applied" || out["credential"] != "compat-token-1" || out["token"] == nil {
		t.Fatalf("add: %d %v", code, out)
	}
	_, me = f.do("GET", "/api/v1/me/credentials", nil)
	var row map[string]any
	for _, cr := range me["credentials"].([]any) {
		if cr := cr.(map[string]any); cr["id"] == "compat-token-1" {
			row = cr
		}
	}
	if row == nil || row["method"] != "compat-token" || row["tokenFormat"] != "bearer" || row["tokenDigest"] != nil {
		t.Fatalf("row: %v", me)
	}
	code, out = f.do("POST", "/api/v1/ops", map[string]any{"opId": op(), "action": sfc.ActionDeleteCompatCredential, "principal": "u-admin", "expected": me["accountRevision"],
		"payload": map[string]any{"User": "u-admin", "Credential": "compat-token-1"}})
	if opState(t, code, out) != "applied" {
		t.Fatalf("delete: %d %v", code, out)
	}
}
