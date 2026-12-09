// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/http"
	"slices"

	"github.com/jay94ks/seafield/internal/secrets"
	"github.com/jay94ks/seafield/internal/web/sfc"
	"github.com/jay94ks/seafield/internal/web/store"
)

// Secret value generator (Jay 2026-11-29 19:52–19:54 KST). sfc-web makes the
// value, writes it through the same value write as a typed one, and puts it
// in that one response only. It is never stored (bbolt, logs, op digest) and
// never goes to the AI.

// genSpec is one key's generator: kind and its size.
//
//	hex       bytes (1..1024, default 32), lowercase hex
//	string    length (1..4096, default 32), alphabet alnum (default) |
//	          alpha | digits | base64url
//	password  length (8..256, default 24), symbols (default true): at least
//	          one lower, upper, digit (and symbol)
//	aes-key   bits 128 | 192 | 256 (default), base64
//	chacha20-key  32 bytes, base64
//	hmac-key  bytes (16..128, default 32), base64
//	ed25519 | ecdsa (curve p256 (default) | p384 | p521) | rsa (bits 2048 |
//	          3072 (default) | 4096): PKCS#8 PEM private key; the public key
//	          (PKIX PEM) comes back beside it
//	uuid      a random UUID v4
type genSpec struct {
	Kind     string `json:"kind"`
	Bytes    int    `json:"bytes,omitempty"`
	Length   int    `json:"length,omitempty"`
	Alphabet string `json:"alphabet,omitempty"`
	Symbols  *bool  `json:"symbols,omitempty"`
	Bits     int    `json:"bits,omitempty"`
	Curve    string `json:"curve,omitempty"`
}

// generated is one made value as the response shows it once.
type generated struct {
	Value  string `json:"value"`
	Public string `json:"public,omitempty"`
	Kind   string `json:"-"`
}

const (
	alphaLower = "abcdefghijklmnopqrstuvwxyz"
	alphaUpper = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	alphaDigit = "0123456789"
	alphaSym   = "!#$%&*+-.:=?@^_~"
)

func randomBytes(n int) ([]byte, error) {
	b := make([]byte, n)
	_, err := rand.Read(b)
	return b, err
}

func randomFrom(alphabet string, n int) ([]byte, error) {
	out := make([]byte, n)
	max := big.NewInt(int64(len(alphabet)))
	for i := range out {
		k, err := rand.Int(rand.Reader, max)
		if err != nil {
			return nil, err
		}
		out[i] = alphabet[k.Int64()]
	}
	return out, nil
}

func between(v, def, lo, hi int, what string) (int, error) {
	if v == 0 {
		return def, nil
	}
	if v < lo || v > hi {
		return 0, fmt.Errorf("%s: %d..%d", what, lo, hi)
	}
	return v, nil
}

// generate makes one value. The error text names only the bad option.
func (g genSpec) generate() (generated, error) {
	v, err := g.make()
	v.Kind = g.Kind
	return v, err
}

func (g genSpec) make() (generated, error) {
	b64 := func(b []byte) generated { return generated{Value: base64.StdEncoding.EncodeToString(b)} }
	switch g.Kind {
	case "hex":
		n, err := between(g.Bytes, 32, 1, 1024, "bytes")
		if err != nil {
			return generated{}, err
		}
		b, err := randomBytes(n)
		return generated{Value: hex.EncodeToString(b)}, err
	case "string":
		n, err := between(g.Length, 32, 1, 4096, "length")
		if err != nil {
			return generated{}, err
		}
		alphabet := map[string]string{"": alphaLower + alphaUpper + alphaDigit, "alnum": alphaLower + alphaUpper + alphaDigit, "alpha": alphaLower + alphaUpper,
			"digits": alphaDigit, "base64url": alphaLower + alphaUpper + alphaDigit + "-_"}[g.Alphabet]
		if alphabet == "" {
			return generated{}, fmt.Errorf("alphabet: alnum, alpha, digits or base64url")
		}
		b, err := randomFrom(alphabet, n)
		return generated{Value: string(b)}, err
	case "password":
		n, err := between(g.Length, 24, 8, 256, "length")
		if err != nil {
			return generated{}, err
		}
		classes := []string{alphaLower, alphaUpper, alphaDigit}
		if g.Symbols == nil || *g.Symbols {
			classes = append(classes, alphaSym)
		}
		all := ""
		for _, c := range classes {
			all += c
		}
		for {
			b, err := randomFrom(all, n)
			if err != nil {
				return generated{}, err
			}
			if hasEvery(b, classes) {
				return generated{Value: string(b)}, nil
			}
		}
	case "aes-key":
		bits := g.Bits
		if bits == 0 {
			bits = 256
		}
		if bits != 128 && bits != 192 && bits != 256 {
			return generated{}, fmt.Errorf("bits: 128, 192 or 256")
		}
		b, err := randomBytes(bits / 8)
		return b64(b), err
	case "chacha20-key":
		b, err := randomBytes(32)
		return b64(b), err
	case "hmac-key":
		n, err := between(g.Bytes, 32, 16, 128, "bytes")
		if err != nil {
			return generated{}, err
		}
		b, err := randomBytes(n)
		return b64(b), err
	case "ed25519":
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return generated{}, err
		}
		return keyPair(priv, pub)
	case "ecdsa":
		curve := map[string]elliptic.Curve{"": elliptic.P256(), "p256": elliptic.P256(), "p384": elliptic.P384(), "p521": elliptic.P521()}[g.Curve]
		if curve == nil {
			return generated{}, fmt.Errorf("curve: p256, p384 or p521")
		}
		k, err := ecdsa.GenerateKey(curve, rand.Reader)
		if err != nil {
			return generated{}, err
		}
		return keyPair(k, &k.PublicKey)
	case "rsa":
		bits := g.Bits
		if bits == 0 {
			bits = 3072
		}
		if bits != 2048 && bits != 3072 && bits != 4096 {
			return generated{}, fmt.Errorf("bits: 2048, 3072 or 4096")
		}
		k, err := rsa.GenerateKey(rand.Reader, bits)
		if err != nil {
			return generated{}, err
		}
		return keyPair(k, &k.PublicKey)
	case "uuid":
		b, err := randomBytes(16)
		if err != nil {
			return generated{}, err
		}
		b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
		return generated{Value: fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])}, nil
	}
	return generated{}, fmt.Errorf("kind: hex, string, password, aes-key, chacha20-key, hmac-key, ed25519, ecdsa, rsa or uuid")
}

func hasEvery(b []byte, classes []string) bool {
	for _, c := range classes {
		found := false
		for _, x := range b {
			for i := 0; i < len(c) && !found; i++ {
				found = c[i] == x
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func keyPair(priv, pub any) (generated, error) {
	p8, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return generated{}, err
	}
	pk, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return generated{}, err
	}
	return generated{Value: string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: p8})),
		Public: string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pk}))}, nil
}

// GET /t/{t}/vault/public?id=OBJECT (and /vault/public for the cluster
// Vault) → {object, keys:{KEY: {kind, public, at}}}: the public keys of
// the pairs sfc-web generated into the Secret's last web write. A later
// write that did not generate them clears them. The caller must be able
// to read the object (the vault list).
func (s *Server) handleVaultPublic(w http.ResponseWriter, r *http.Request, ws *webSession) {
	realm := r.PathValue("t")
	type view struct {
		Object string                          `json:"object"`
		Keys   map[string]store.VaultPublicKey `json:"keys"`
	}
	read(s, w, r, ws, func(ctx context.Context, c sfc.Conn) (view, error) {
		id := r.URL.Query().Get("id")
		if !storageIDRE.MatchString(id) {
			return view{}, invalid("id: a vault object ID")
		}
		v, err := findVaultObject(ctx, c, realm, id)
		if err != nil {
			return view{}, err
		}
		keys := map[string]store.VaultPublicKey{}
		if v.Kind == "object" && v.Status != string(secrets.Retired) {
			p, err := s.opt.Store.GetVaultPublicKeys(realm, id)
			if err != nil {
				return view{}, err
			}
			for k, pk := range p.Keys {
				if slices.Contains(v.Keys, k) {
					keys[k] = pk
				}
			}
		}
		return view{Object: id, Keys: keys}, nil
	})
}
