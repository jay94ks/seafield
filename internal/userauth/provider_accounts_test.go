// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"fmt"
	"strings"
	"testing"
)

func TestProviderSecretRequestsStayOnTheirOwnMode(t *testing.T) {
	nonce := [32]byte{1}
	seal := ProviderCredentialInput{Request: "op-1", Account: "hs", Vendor: "hostinger", AccessKey: []byte("TOKEN")}
	ok := SecretRequest{Schema: 1, Nonce: nonce, ID: "op-1", Mode: "provider-credential", ProviderCredential: &seal}
	if !validSecretRequest(ok) {
		t.Fatal("seal request refused")
	}
	for name, q := range map[string]SecretRequest{
		"wrong id":   {Schema: 1, Nonce: nonce, ID: "op-2", Mode: "provider-credential", ProviderCredential: &seal},
		"wrong mode": {Schema: 1, Nonce: nonce, ID: "op-1", Mode: "execute", ProviderCredential: &seal},
		"with key":   {Schema: 1, Nonce: nonce, ID: "op-1", Mode: "provider-credential", ProviderCredential: &seal, ProviderKey: &ProviderKeyRequest{Account: "hs", Feature: "dns", Purpose: "dns-read"}},
		"values":     {Schema: 1, Nonce: nonce, ID: "op-1", Mode: "provider-credential", ProviderCredential: &seal, Values: map[string][]byte{"a": nil}},
	} {
		if validSecretRequest(q) {
			t.Error(name, "accepted")
		}
	}
	for _, in := range []ProviderCredentialInput{
		{Request: "op-1", Account: "hs", Vendor: "hostinger"},                             // a token vendor needs the token
		{Request: "op-1", Account: "hs", Vendor: "nope", AccessKey: []byte("T")},          // unknown vendor
		{Request: "op-1", Account: "le", Vendor: "letsencrypt", AccessKey: []byte("kid")}, // EAB needs both halves
		{Request: "op-1", Account: "Bad", Vendor: "hostinger", AccessKey: []byte("T")},    // account name
		{Request: "op-1", Account: "hs", Vendor: "hostinger", AccessKey: []byte(strings.Repeat("x", 257))},
	} {
		if validProviderCredentialInput(in) {
			t.Errorf("input %+v accepted", in.Account)
		}
	}
	if !validProviderCredentialInput(ProviderCredentialInput{Request: "op-1", Account: "le", Vendor: "letsencrypt"}) {
		t.Fatal("ACME without EAB refused")
	}

	borrow := SecretRequest{Schema: 1, Nonce: nonce, ID: "b-1", Mode: "provider-key", ProviderKey: &ProviderKeyRequest{Account: "hs", Feature: "dns", Purpose: "dns-change"}}
	if !validSecretRequest(borrow) {
		t.Fatal("borrow refused")
	}
	for _, k := range []ProviderKeyRequest{{Account: "hs", Feature: "vps-owned", Purpose: "dns-read"}, {Account: "hs", Feature: "dns", Purpose: "acme-order"}, {Account: "hs", Feature: "acme"}} {
		q := borrow
		q.ProviderKey = &k
		if validSecretRequest(q) {
			t.Errorf("borrow %+v accepted", k)
		}
	}
	// A key never prints.
	key := ProviderKey{Account: "hs", Feature: "dns", AccessKey: []byte("TOKEN")}
	if s := fmt.Sprintf("%v %+v", key, key); strings.Contains(s, "TOKEN") {
		t.Fatal("key printed:", s)
	}
	key.Clear()
	if string(key.AccessKey) == "TOKEN" {
		t.Fatal("not cleared")
	}
}
