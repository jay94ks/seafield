// SPDX-License-Identifier: Apache-2.0

package server

import (
	"fmt"
	"testing"

	"github.com/jay94ks/seafield/internal/web/sfc"
)

func pwLogin(t *testing.T, f *fixture, user, secret string) int {
	t.Helper()
	_, out := f.do("POST", "/api/v1/auth/credential/challenge", map[string]any{"username": user, "method": "password"})
	code, _ := f.do("POST", "/api/v1/auth/credential/login", map[string]any{"ticketId": out["ticketId"], "secret": secret})
	return code
}

func TestFakeOwnPasswordAndAdminReset(t *testing.T) {
	f, _ := newFakeFixture(t)
	n := 0
	op := func() string { n++; return fmt.Sprintf("3b3c4d5e-0000-4000-8000-%012d", n) }
	if code := pwLogin(t, f, "admin", "admin"); code != 200 {
		t.Fatalf("admin login: %d", code)
	}
	rev := func() any { _, me := f.do("GET", "/api/v1/me/credentials", nil); return me["accountRevision"] }

	// shape and strength are refused before anything is staged
	if code, out := f.do("POST", "/api/v1/me/password", map[string]any{"opId": op(), "expected": rev(), "password": "short", "current": "admin", "credential": "password-20261215090000"}); code != 422 || errCode(out) != "password-too-short" {
		t.Fatalf("short: %d %v", code, out)
	}
	if code, out := f.do("POST", "/api/v1/me/password", map[string]any{"opId": op(), "expected": rev(), "password": "adm-new-pw", "credential": "password-20261215090000"}); code != 400 {
		t.Fatalf("neither current nor proof: %d %v", code, out)
	}
	if code, out := f.do("POST", "/api/v1/me/password", map[string]any{"opId": op(), "expected": rev(), "password": "adm-new-pw", "current": "admin", "credential": "not-a-name"}); code != 400 {
		t.Fatalf("name: %d %v", code, out)
	}
	// a wrong current password changes nothing
	if code, out := f.do("POST", "/api/v1/me/password", map[string]any{"opId": op(), "expected": rev(), "password": "adm-new-pw", "current": "wrong", "credential": "password-20261215090000"}); code != 403 || errCode(out) != "denied" {
		t.Fatalf("wrong current: %d %v", code, out)
	}
	// the right one turns the old password off in the same change
	code, out := f.do("POST", "/api/v1/me/password", map[string]any{"opId": op(), "expected": rev(), "password": "adm-new-pw", "current": "admin", "credential": "password-20261215090000"})
	if opState(t, code, out) != "applied" || out["credential"] != "password-20261215090000" {
		t.Fatalf("own password: %d %v", code, out)
	}
	f.do("POST", "/api/v1/auth/logout", nil)
	if pwLogin(t, f, "admin", "admin") == 200 {
		t.Fatal("the old password still logs in")
	}
	if code := pwLogin(t, f, "admin", "adm-new-pw"); code != 200 {
		t.Fatalf("new password login: %d", code)
	}

	// the administrator gives another account a password, then resets it
	code, out = f.do("POST", "/api/v1/ops", map[string]any{"opId": op(), "action": sfc.ActionPutUser, "principal": "u-admin", "expected": 0,
		"payload": map[string]any{"ID": "u-dana", "Username": "dana", "Enabled": true}})
	if opState(t, code, out) != "applied" {
		t.Fatalf("put-user: %d %v", code, out)
	}
	if code, out := f.do("POST", "/api/v1/users/dana/password", map[string]any{"opId": op(), "password": "12345"}); code != 422 || errCode(out) != "password-too-short" {
		t.Fatalf("short admin password: %d %v", code, out)
	}
	code, out = f.do("POST", "/api/v1/users/dana/password", map[string]any{"opId": op(), "password": "dana-pw-1"})
	if opState(t, code, out) != "applied" {
		t.Fatalf("first password: %d %v", code, out)
	}
	code, out = f.do("POST", "/api/v1/users/dana/password", map[string]any{"opId": op(), "password": "dana-pw-2"})
	if opState(t, code, out) != "applied" {
		t.Fatalf("reset: %d %v", code, out)
	}
	f.do("POST", "/api/v1/auth/logout", nil)
	if pwLogin(t, f, "dana", "dana-pw-1") == 200 {
		t.Fatal("the replaced password still logs in")
	}
	if code := pwLogin(t, f, "dana", "dana-pw-2"); code != 200 {
		t.Fatalf("reset login: %d", code)
	}
	// a plain account cannot reset another's password
	if code, out := f.do("POST", "/api/v1/users/admin/password", map[string]any{"opId": op(), "password": "hijack-pw"}); code != 403 {
		t.Fatalf("non-admin reset: %d %v", code, out)
	}
}
