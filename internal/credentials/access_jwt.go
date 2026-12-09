// SPDX-License-Identifier: Apache-2.0

package credentials

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
)

// Access JWTs (user account contract (1) "access JWT"): what a pair
// token's refresh exchange (and later a federation exchange) gives. A
// member node signs it with its identity key (Ed25519): header alg EdDSA,
// typ sfc-access+jwt, kid the node's identity key in hex. It is not stored;
// an access point takes it only from a current member key and checks the
// credential and its revision (crev) on the current catalog every time.
// Its signing input starts with "eyJ", so it never matches an internal
// signature (those start with an "sfc-…\x00" domain prefix).

const (
	AccessJWTType = "sfc-access+jwt"
	// MaxAccessJWT bounds a presented token.
	MaxAccessJWT = 2048
)

var ErrAccessJWT = errors.New("not a valid access token")

type accessJWTHeader struct {
	Alg string `json:"alg"`
	Typ string `json:"typ"`
	Kid string `json:"kid"`
}

// AccessClaims are an access JWT's claims.
type AccessClaims struct {
	Issuer     string `json:"iss"` // cluster ID, hex
	Subject    string `json:"sub"` // user ID
	Audience   string `json:"aud"` // purpose
	Credential string `json:"cred"`
	Revision   uint64 `json:"crev"`
	IssuedAt   int64  `json:"iat"`
	ExpiresAt  int64  `json:"exp"`
	ID         string `json:"jti"`
}

// SignAccessJWT signs claims as the node whose identity key is key (its
// public key is the kid). It sets jti.
func SignAccessJWT(claims AccessClaims, key ed25519.PrivateKey) (string, error) {
	var jti [16]byte
	if _, err := rand.Read(jti[:]); err != nil {
		return "", err
	}
	claims.ID = hex.EncodeToString(jti[:])
	header, _ := json.Marshal(accessJWTHeader{Alg: "EdDSA", Typ: AccessJWTType, Kid: hex.EncodeToString(key.Public().(ed25519.PublicKey))})
	body, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	input := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(body)
	return input + "." + base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, []byte(input))), nil
}

// LooksLikeAccessJWT tells an access JWT from a password or compat token
// by shape only.
func LooksLikeAccessJWT(token []byte) bool {
	return len(token) <= MaxAccessJWT && bytes.HasPrefix(token, []byte("eyJ")) && bytes.Count(token, []byte(".")) == 2
}

// ParseAccessJWT checks the token's shape and signature and returns the
// signing key (from kid) and the claims. The caller checks that the key is
// a current member's, the issuer, the expiry and the credential.
func ParseAccessJWT(token []byte) ([32]byte, AccessClaims, error) {
	var key [32]byte
	if !LooksLikeAccessJWT(token) {
		return key, AccessClaims{}, ErrAccessJWT
	}
	parts := strings.Split(string(token), ".")
	raw := make([][]byte, 3)
	for i, p := range parts {
		b, err := base64.RawURLEncoding.Strict().DecodeString(p)
		if err != nil {
			return key, AccessClaims{}, ErrAccessJWT
		}
		raw[i] = b
	}
	var h accessJWTHeader
	if strictJSON(raw[0], &h) != nil || h.Alg != "EdDSA" || h.Typ != AccessJWTType || len(h.Kid) != 64 {
		return key, AccessClaims{}, ErrAccessJWT
	}
	k, err := hex.DecodeString(h.Kid)
	if err != nil || hex.EncodeToString(k) != h.Kid || len(raw[2]) != ed25519.SignatureSize {
		return key, AccessClaims{}, ErrAccessJWT
	}
	copy(key[:], k)
	if !ed25519.Verify(ed25519.PublicKey(k), []byte(parts[0]+"."+parts[1]), raw[2]) {
		return key, AccessClaims{}, ErrAccessJWT
	}
	var c AccessClaims
	if strictJSON(raw[1], &c) != nil || c.Subject == "" || c.Credential == "" || c.Revision == 0 || c.IssuedAt <= 0 || c.ExpiresAt <= c.IssuedAt || c.ID == "" {
		return key, AccessClaims{}, ErrAccessJWT
	}
	return key, c, nil
}

func strictJSON(raw []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if d.More() {
		return ErrAccessJWT
	}
	return nil
}
