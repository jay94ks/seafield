// SPDX-License-Identifier: Apache-2.0

package federation

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"strings"
	"testing"
)

var enc = base64.RawURLEncoding.EncodeToString

// Sign makes a compact JWT for tests.
func sign(t testing.TB, alg, kid string, claims map[string]any, key crypto.Signer) string {
	t.Helper()
	h, _ := json.Marshal(map[string]string{"alg": alg, "kid": kid, "typ": "JWT"})
	c, _ := json.Marshal(claims)
	input := enc(h) + "." + enc(c)
	var sig []byte
	var err error
	switch alg {
	case AlgEdDSA:
		sig, err = key.Sign(rand.Reader, []byte(input), crypto.Hash(0))
	case AlgES256:
		d := sha256.Sum256([]byte(input))
		r, s, e := ecdsa.Sign(rand.Reader, key.(*ecdsa.PrivateKey), d[:])
		sig, err = append(r.FillBytes(make([]byte, 32)), s.FillBytes(make([]byte, 32))...), e
	case AlgRS256:
		d := sha256.Sum256([]byte(input))
		sig, err = rsa.SignPKCS1v15(rand.Reader, key.(*rsa.PrivateKey), crypto.SHA256, d[:])
	}
	if err != nil {
		t.Fatal(err)
	}
	return input + "." + enc(sig)
}

func jwkOf(t testing.TB, key crypto.PublicKey) string {
	t.Helper()
	var m map[string]string
	switch k := key.(type) {
	case ed25519.PublicKey:
		m = map[string]string{"kty": "OKP", "crv": "Ed25519", "x": enc(k)}
	case *ecdsa.PublicKey:
		m = map[string]string{"kty": "EC", "crv": "P-256", "x": enc(k.X.FillBytes(make([]byte, 32))), "y": enc(k.Y.FillBytes(make([]byte, 32)))}
	case *rsa.PublicKey:
		m = map[string]string{"kty": "RSA", "n": enc(k.N.Bytes()), "e": enc(big.NewInt(int64(k.E)).Bytes())}
	}
	raw, _ := json.Marshal(m)
	return string(raw)
}

// Registered keys of the three algorithms parse and verify their own
// signatures only; a key for another alg, a private member, a weak RSA key
// or a point off the curve is refused; a token with another alg, no kid,
// a changed payload, a crit header or a bad shape is refused; aud may be a list; times
// are read as whole seconds.
func TestFederationKeysAndTokens(t *testing.T) {
	_, ed, _ := ed25519.GenerateKey(rand.Reader)
	ec, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	rs, _ := rsa.GenerateKey(rand.Reader, 2048)
	claims := map[string]any{"iss": "https://ci.example", "aud": []string{"other", "sfc"}, "sub": "repo:shop/app:ref:refs/heads/main", "exp": 1700000000.0, "jti": "j1"}
	for _, tc := range []struct {
		alg string
		key crypto.Signer
	}{{AlgEdDSA, ed}, {AlgES256, ec}, {AlgRS256, rs}} {
		public, err := PublicKey(tc.alg, []byte(jwkOf(t, tc.key.Public())))
		if err != nil {
			t.Fatal(tc.alg, err)
		}
		token, err := Parse([]byte(sign(t, tc.alg, "k1", claims, tc.key)))
		if err != nil || token.Header.Kid != "k1" || token.Verify(public) != nil {
			t.Fatal(tc.alg, "verify", err)
		}
		if !token.Audience("sfc") || token.Audience("nope") {
			t.Fatal("aud list")
		}
		if sub, ok := token.String("sub"); !ok || !strings.HasPrefix(sub, "repo:shop/") {
			t.Fatal("sub")
		}
		if exp, ok := token.Time("exp"); !ok || exp != 1700000000 {
			t.Fatal("exp", exp)
		}
		// Changed payload.
		parts := strings.Split(sign(t, tc.alg, "k1", claims, tc.key), ".")
		forged, _ := json.Marshal(map[string]any{"iss": "https://ci.example", "sub": "repo:other", "exp": 1, "jti": "j"})
		bad, err := Parse([]byte(parts[0] + "." + enc(forged) + "." + parts[2]))
		if err != nil || bad.Verify(public) == nil {
			t.Fatal(tc.alg, "forged payload verified")
		}
	}
	// A signature checked with another algorithm's key.
	edPub, _ := PublicKey(AlgEdDSA, []byte(jwkOf(t, ed.Public())))
	token, _ := Parse([]byte(sign(t, AlgES256, "k1", claims, ec)))
	if token.Verify(edPub) == nil {
		t.Fatal("cross-alg verify")
	}
	weak, _ := rsa.GenerateKey(rand.Reader, 1024)
	for name, bad := range map[string][2]string{
		"alg mismatch":  {AlgES256, jwkOf(t, ed.Public())},
		"weak rsa":      {AlgRS256, jwkOf(t, weak.Public())},
		"private":       {AlgEdDSA, strings.TrimSuffix(jwkOf(t, ed.Public()), "}") + `,"d":"AAAA"}`},
		"off curve":     {AlgES256, `{"kty":"EC","crv":"P-256","x":"` + enc(make([]byte, 32)) + `","y":"` + enc(bytes.Repeat([]byte{1}, 32)) + `"}`},
		"unknown alg":   {"HS256", jwkOf(t, ed.Public())},
		"enc use":       {AlgEdDSA, strings.TrimSuffix(jwkOf(t, ed.Public()), "}") + `,"use":"enc"}`},
		"wrong alg tag": {AlgEdDSA, strings.TrimSuffix(jwkOf(t, ed.Public()), "}") + `,"alg":"RS256"}`},
	} {
		if _, err := PublicKey(bad[0], []byte(bad[1])); err == nil {
			t.Fatal("key accepted:", name)
		}
	}
	h := func(m map[string]string) string { raw, _ := json.Marshal(m); return enc(raw) }
	body := enc([]byte(`{"iss":"x"}`))
	for name, raw := range map[string]string{
		"hs256":    h(map[string]string{"alg": "HS256", "kid": "k"}) + "." + body + ".c2ln",
		"none":     h(map[string]string{"alg": "none", "kid": "k"}) + "." + body + ".",
		"no kid":   h(map[string]string{"alg": "EdDSA"}) + "." + body + ".c2ln",
		"crit":     enc([]byte(`{"alg":"EdDSA","kid":"k","crit":["exp"],"exp":1}`)) + "." + body + ".c2ln",
		"two dots": h(map[string]string{"alg": "EdDSA", "kid": "k"}) + "." + body,
		"padding":  h(map[string]string{"alg": "EdDSA", "kid": "k"}) + "=." + body + ".c2ln",
		"too long": h(map[string]string{"alg": "EdDSA", "kid": "k"}) + "." + body + "." + strings.Repeat("A", MaxToken),
	} {
		if _, err := Parse([]byte(raw)); err == nil {
			t.Fatal("token accepted:", name)
		}
	}
}
