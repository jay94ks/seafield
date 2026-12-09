// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"strings"
	"testing"
)

// Access JWTs: signed with the node key named by kid, parsed back to that
// key and the claims; any change to header, claims or signature, another
// alg or typ, an unknown claim or a token past the size bound is refused;
// a compat token or a password is not taken for one.
func TestAccessJWTSignParseAndRefuse(t *testing.T) {
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, 32))
	claims := AccessClaims{Issuer: "c0ffee", Subject: "alice", Audience: "registry", Credential: "ci", Revision: 9, IssuedAt: 100, ExpiresAt: 3700}
	token, err := SignAccessJWT(claims, key)
	if err != nil {
		t.Fatal(err)
	}
	signer, got, err := ParseAccessJWT([]byte(token))
	if err != nil || signer != [32]byte(key.Public().(ed25519.PublicKey)) || got.ID == "" {
		t.Fatal("parse", err)
	}
	got.ID = ""
	if got != claims {
		t.Fatal("claims", got)
	}
	again, _ := SignAccessJWT(claims, key)
	if again == token {
		t.Fatal("jti repeated")
	}
	parts := strings.Split(token, ".")
	enc := base64.RawURLEncoding.EncodeToString
	other := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{8}, 32))
	forged, _ := SignAccessJWT(claims, other)
	fparts := strings.Split(forged, ".")
	for name, bad := range map[string]string{
		"claims changed": parts[0] + "." + enc([]byte(`{"iss":"c0ffee","sub":"admin","aud":"registry","cred":"ci","crev":9,"iat":100,"exp":3700,"jti":"x"}`)) + "." + parts[2],
		"other signer":   parts[0] + "." + fparts[1] + "." + fparts[2],
		"key swapped":    fparts[0] + "." + parts[1] + "." + parts[2],
		"alg none":       enc([]byte(`{"alg":"none","typ":"sfc-access+jwt","kid":"`+strings.Repeat("0", 64)+`"}`)) + "." + parts[1] + ".",
		"unknown claim":  parts[0] + "." + enc([]byte(`{"iss":"c0ffee","sub":"alice","aud":"registry","cred":"ci","crev":9,"iat":100,"exp":3700,"jti":"x","adm":true}`)) + "." + parts[2],
		"padded":         parts[0] + "=." + parts[1] + "." + parts[2],
		"too long":       token + strings.Repeat("A", MaxAccessJWT),
		"compat token":   "sfr_" + strings.Repeat("A", 43),
		"password":       "eyJhbGciOi.not.jwt",
		"two parts":      parts[0] + "." + parts[1],
	} {
		if _, _, err := ParseAccessJWT([]byte(bad)); err == nil {
			t.Fatal("accepted:", name)
		}
	}
	expired := claims
	expired.ExpiresAt = expired.IssuedAt
	bad, _ := SignAccessJWT(expired, key)
	if _, _, err := ParseAccessJWT([]byte(bad)); err == nil {
		t.Fatal("accepted exp <= iat")
	}
}
