// SPDX-License-Identifier: Apache-2.0

package exportsource

import (
	"errors"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
)

func never(string) (bool, error) { return false, nil }

const ref = "vault/builtin/system/credentials/c1@1"

func TestUsersCarryPublicRecordsWholeAndNameTheVerifiers(t *testing.T) {
	key := [32]byte{0xab}
	users, creds, err := Users([]access.User{{
		ID: "u1", Username: "kim", Revision: 6, Enabled: true, SystemAdmin: true,
		Credentials: []access.Credential{
			{ID: "k1", Method: access.PrivateKey, PublicKey: key, Enabled: true, Label: "laptop", Revision: 9},
			{ID: "p1", Method: access.Password, VerifierRef: ref, Enabled: true},
			{ID: "t1", Method: access.CompatToken, Enabled: true, TokenFormat: "bearer", TokenDigest: "abcd"},
			{ID: "r1", Method: access.RecoveryCard, VerifierRef: "vault/builtin/system/credentials/r1@1", Enabled: true, Recovery: &access.RecoveryState{Serial: "c-3"}},
		},
	}}, []access.Membership{{Tenant: "shop", User: "u1", Role: access.Manager, Enabled: true}}, never)
	if err != nil || len(users) != 1 || users[0].OldID != "u1" || users[0].OldRevision != 6 || users[0].HasSecret {
		t.Fatalf("users=%+v err=%v", users, err)
	}
	d := string(users[0].Data)
	for _, want := range []string{`"Label":"laptop"`, `"TokenDigest":"abcd"`, `"Serial":"c-3"`, `"Tenant":"shop"`, `"VerifierRef":"` + ref + `"`} {
		if !strings.Contains(d, want) {
			t.Fatalf("%s missing in %s", want, d)
		}
	}
	if strings.Contains(d, `"Revision":9`) {
		t.Fatalf("a credential revision leaked: %s", d)
	}
	// Only the two credentials with a verifier reference are sealed.
	if len(creds) != 2 || creds[0].OldID != ref || !creds[0].HasSecret || creds[0].OldRevision != 1 {
		t.Fatalf("creds = %+v", creds)
	}
}

func TestUsersRefuseWhatCannotMoveByName(t *testing.T) {
	one := func(c access.Credential, consumed func(string) (bool, error)) error {
		_, _, err := Users([]access.User{{ID: "u1", Username: "x", Enabled: true, Credentials: []access.Credential{c}}}, nil, consumed)
		return err
	}
	if err := one(access.Credential{ID: "c", Method: access.Password, VerifierRef: "vault/ext/x@1", Enabled: true}, never); err == nil || !strings.Contains(err.Error(), "external") {
		t.Fatalf("external: %v", err)
	}
	used := func(string) (bool, error) { return true, nil }
	if err := one(access.Credential{ID: "c", Method: access.Token, VerifierRef: ref, Enabled: true}, used); err == nil || !strings.Contains(err.Error(), "already used") || !strings.Contains(err.Error(), "c") {
		t.Fatalf("consumed: %v", err)
	}
	broken := errors.New("book unreadable")
	if err := one(access.Credential{ID: "c", Method: access.Token, VerifierRef: ref}, func(string) (bool, error) { return false, broken }); !errors.Is(err, broken) {
		t.Fatalf("a failed consumed check must fail the export: %v", err)
	}
	if err := one(access.Credential{ID: "c", Method: access.Password}, never); err == nil {
		t.Fatal("a password without a verifier reference was exported")
	}
}
