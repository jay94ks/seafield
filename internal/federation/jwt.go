// SPDX-License-Identifier: Apache-2.0

// Package federation checks JWTs from an outside issuer (a CI's OIDC
// provider, a company IdP) against public keys registered in the cluster
// beforehand (user account contract (1) "외부 JWT 교환"). It never fetches a
// key: an unknown kid is refused. Only EdDSA (Ed25519), ES256 (P-256) and
// RS256 (RSA 2048–4096 bits) are taken.
package federation

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"strings"
)

const (
	AlgEdDSA = "EdDSA"
	AlgES256 = "ES256"
	AlgRS256 = "RS256"
	// MaxJWK bounds one stored public key; MaxToken a presented JWT.
	MaxJWK   = 1024
	MaxToken = 8 << 10
	MaxKid   = 128
)

var (
	ErrKey   = errors.New("not a usable public key")
	ErrToken = errors.New("not a valid external token")
)

type jwk struct {
	Kty string `json:"kty"`
	Crv string `json:"crv,omitempty"`
	X   string `json:"x,omitempty"`
	Y   string `json:"y,omitempty"`
	N   string `json:"n,omitempty"`
	E   string `json:"e,omitempty"`
	// Accepted and ignored: what a JWKS document usually carries.
	Kid string `json:"kid,omitempty"`
	Alg string `json:"alg,omitempty"`
	Use string `json:"use,omitempty"`
}

func b64(s string) ([]byte, error) { return base64.RawURLEncoding.Strict().DecodeString(s) }

// PublicKey parses raw (a JWK with public members only) as a key for alg.
func PublicKey(alg string, raw []byte) (crypto.PublicKey, error) {
	if len(raw) == 0 || len(raw) > MaxJWK {
		return nil, ErrKey
	}
	var k jwk
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&k) != nil || d.More() || k.Use != "" && k.Use != "sig" || k.Alg != "" && k.Alg != alg {
		return nil, ErrKey
	}
	switch alg {
	case AlgEdDSA:
		x, err := b64(k.X)
		if k.Kty != "OKP" || k.Crv != "Ed25519" || err != nil || len(x) != ed25519.PublicKeySize || k.Y != "" || k.N != "" || k.E != "" {
			return nil, ErrKey
		}
		return ed25519.PublicKey(x), nil
	case AlgES256:
		x, errX := b64(k.X)
		y, errY := b64(k.Y)
		if k.Kty != "EC" || k.Crv != "P-256" || errX != nil || errY != nil || len(x) != 32 || len(y) != 32 || k.N != "" || k.E != "" {
			return nil, ErrKey
		}
		key := &ecdsa.PublicKey{Curve: elliptic.P256(), X: new(big.Int).SetBytes(x), Y: new(big.Int).SetBytes(y)}
		if !key.Curve.IsOnCurve(key.X, key.Y) {
			return nil, ErrKey
		}
		return key, nil
	case AlgRS256:
		n, errN := b64(k.N)
		e, errE := b64(k.E)
		if k.Kty != "RSA" || k.Crv != "" || k.X != "" || k.Y != "" || errN != nil || errE != nil || len(e) == 0 || len(e) > 4 || e[0] == 0 || len(n) == 0 || n[0] == 0 {
			return nil, ErrKey
		}
		key := &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
		if bits := key.N.BitLen(); bits < 2048 || bits > 4096 || key.E < 3 || key.E%2 == 0 {
			return nil, ErrKey
		}
		return key, nil
	}
	return nil, ErrKey
}

// Header is what a token names before any key is chosen.
type Header struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	Typ string `json:"typ,omitempty"`
}

// Token is a presented JWT split and decoded; nothing is verified yet.
type Token struct {
	Header Header
	// Claims are the payload's members; only those the caller asks for
	// are read (strings and numbers).
	Claims map[string]json.RawMessage
	input  []byte
	sig    []byte
}

// Parse splits a compact JWT. The caller picks the key by Header.Kid and
// calls Verify.
func Parse(raw []byte) (Token, error) {
	if len(raw) == 0 || len(raw) > MaxToken || bytes.Count(raw, []byte(".")) != 2 {
		return Token{}, ErrToken
	}
	parts := strings.Split(string(raw), ".")
	header, errH := b64(parts[0])
	payload, errP := b64(parts[1])
	sig, errS := b64(parts[2])
	if errH != nil || errP != nil || errS != nil || len(sig) == 0 {
		return Token{}, ErrToken
	}
	var t Token
	if json.Unmarshal(header, &t.Header) != nil || t.Header.Kid == "" || len(t.Header.Kid) > MaxKid {
		return Token{}, ErrToken
	}
	// A header naming critical extensions asks for handling this code
	// does not do; RFC 7515 4.1.11 says to refuse it.
	var crit struct {
		Crit json.RawMessage `json:"crit"`
	}
	if json.Unmarshal(header, &crit) != nil || crit.Crit != nil {
		return Token{}, ErrToken
	}
	if t.Header.Alg != AlgEdDSA && t.Header.Alg != AlgES256 && t.Header.Alg != AlgRS256 {
		return Token{}, ErrToken
	}
	d := json.NewDecoder(bytes.NewReader(payload))
	d.UseNumber()
	if d.Decode(&t.Claims) != nil || d.More() || t.Claims == nil {
		return Token{}, ErrToken
	}
	t.input, t.sig = []byte(parts[0]+"."+parts[1]), sig
	return t, nil
}

// Verify checks the signature with key, which must be for the header's alg.
func (t Token) Verify(key crypto.PublicKey) error {
	digest := sha256.Sum256(t.input)
	switch t.Header.Alg {
	case AlgEdDSA:
		k, ok := key.(ed25519.PublicKey)
		if ok && len(t.sig) == ed25519.SignatureSize && ed25519.Verify(k, t.input, t.sig) {
			return nil
		}
	case AlgES256:
		k, ok := key.(*ecdsa.PublicKey)
		if ok && len(t.sig) == 64 && ecdsa.Verify(k, digest[:], new(big.Int).SetBytes(t.sig[:32]), new(big.Int).SetBytes(t.sig[32:])) {
			return nil
		}
	case AlgRS256:
		k, ok := key.(*rsa.PublicKey)
		if ok && rsa.VerifyPKCS1v15(k, crypto.SHA256, digest[:], t.sig) == nil {
			return nil
		}
	}
	return ErrToken
}

// String is claim name as a string, if it is one.
func (t Token) String(name string) (string, bool) {
	raw, ok := t.Claims[name]
	if !ok {
		return "", false
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return "", false
	}
	return s, true
}

// Audience reports whether aud (a string or a list of strings) holds want.
func (t Token) Audience(want string) bool {
	raw, ok := t.Claims["aud"]
	if !ok {
		return false
	}
	var one string
	if json.Unmarshal(raw, &one) == nil {
		return one == want
	}
	var list []string
	if json.Unmarshal(raw, &list) != nil {
		return false
	}
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

// Time is a NumericDate claim in whole seconds, if present and valid.
func (t Token) Time(name string) (int64, bool) {
	raw, ok := t.Claims[name]
	if !ok {
		return 0, false
	}
	var n json.Number
	if json.Unmarshal(raw, &n) != nil {
		return 0, false
	}
	v, err := n.Int64()
	if err != nil {
		f, ferr := n.Float64()
		if ferr != nil || f < 0 || f > 1<<62 {
			return 0, false
		}
		v = int64(f)
	}
	return v, v >= 0
}
