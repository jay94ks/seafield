// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"strings"
	"testing"
)

// Key files: a JWK (kid from the file or --kid, alg from the key type) or a
// JWKS; only public members are kept; a private key or an unknown key type
// is refused. Claim rules: NAME=VALUE, * suffix for a prefix, sub required.
func TestFederationKeyFilesAndClaims(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	x := base64.RawURLEncoding.EncodeToString(pub)
	one := `{"kty":"OKP","crv":"Ed25519","x":"` + x + `","use":"sig"}`
	keys, err := federationKeys([]byte(one), "k1")
	if err != nil || len(keys) != 1 || keys[0].Kid != "k1" || keys[0].Alg != "EdDSA" || strings.Contains(keys[0].JWK, "use") {
		t.Fatal("jwk", keys, err)
	}
	if _, err = federationKeys([]byte(one), ""); err == nil {
		t.Fatal("a JWK without kid accepted")
	}
	set := `{"keys":[{"kty":"OKP","crv":"Ed25519","x":"` + x + `","kid":"a"},{"kty":"OKP","crv":"Ed25519","x":"` + x + `","kid":"b","alg":"EdDSA"}]}`
	if keys, err = federationKeys([]byte(set), ""); err != nil || len(keys) != 2 || keys[1].Kid != "b" {
		t.Fatal("jwks", keys, err)
	}
	if _, err = federationKeys([]byte(set), "c"); err == nil {
		t.Fatal("--kid with a JWKS accepted")
	}
	if _, err = federationKeys([]byte(`{"kty":"OKP","crv":"Ed25519","x":"`+x+`","d":"AAAA","kid":"p"}`), ""); err == nil {
		t.Fatal("private key accepted")
	}
	if _, err = federationKeys([]byte(`{"kty":"oct","k":"AAAA","kid":"s"}`), ""); err == nil {
		t.Fatal("symmetric key accepted")
	}
	if _, err = federationClaims([]string{"sub=repo:shop/app:*"}); err != nil {
		t.Fatal("one repository's refs refused", err)
	}
	claims, err := federationClaims([]string{"sub=repo:shop/*", "ref=refs/heads/main"})
	if err != nil || !claims[0].Prefix || claims[0].Value != "repo:shop/" || claims[1].Prefix {
		t.Fatal("claims", claims, err)
	}
	for _, bad := range [][]string{{"ref=x"}, {"sub"}, {"=x"}, {"sub=*"}, {"sub=repo:*"}} {
		if _, err = federationClaims(bad); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}
