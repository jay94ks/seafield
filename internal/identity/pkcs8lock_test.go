// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"encoding/asn1"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// testdata holds throwaway keys locked with "fixture-pass": one written by
// openssl, one by the web's export.
func TestLoadLockedPrivateKey(t *testing.T) {
	for _, name := range []string{"openssl-aes256", "web-export"} {
		raw, err := os.ReadFile("testdata/" + name + ".pem")
		if err != nil {
			t.Fatal(err)
		}
		want, err := os.ReadFile("testdata/" + name + ".pub")
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "key.pem")
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		ask := func(p string) func() ([]byte, error) { return func() ([]byte, error) { return []byte(p), nil } }
		key, err := LoadPrivateKeyFileAsking(path, ask("fixture-pass"))
		if err != nil {
			t.Fatal(name, err)
		}
		if got := hex.EncodeToString(key[32:]); got != strings.TrimSpace(string(want)) {
			t.Fatal(name, got)
		}
		if _, err := LoadPrivateKeyFileAsking(path, ask("other-pass")); !errors.Is(err, ErrKeyPassphrase) {
			t.Fatal(name, "wrong passphrase:", err)
		}
		if _, err := LoadPrivateKeyFile(path); err == nil || !strings.Contains(err.Error(), "locked") {
			t.Fatal(name, "without a passphrase:", err)
		}
	}
}

func TestUnlockRefusesEndlessRounds(t *testing.T) {
	raw, err := os.ReadFile("testdata/openssl-aes256.pem")
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(raw)
	var k lockedKey
	var p pbes2Params
	var kdf pbkdf2Params
	if err := unmarshalAll(block.Bytes, &k); err != nil {
		t.Fatal(err)
	}
	if err := unmarshalAll(k.Algorithm.Parameters.FullBytes, &p); err != nil {
		t.Fatal(err)
	}
	if err := unmarshalAll(p.KDF.Parameters.FullBytes, &kdf); err != nil {
		t.Fatal(err)
	}
	remake := func(rounds int) []byte {
		marshal := func(v any) []byte {
			b, err := asn1.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			return b
		}
		kdf, p, k := kdf, p, k
		kdf.Rounds = rounds
		p.KDF.Parameters = asn1.RawValue{FullBytes: marshal(kdf)}
		k.Algorithm.Parameters = asn1.RawValue{FullBytes: marshal(p)}
		return marshal(k)
	}
	if out, err := unlockPKCS8(remake(kdf.Rounds), []byte("fixture-pass")); err != nil || len(out) == 0 {
		t.Fatal("rebuilt file:", err)
	}
	for _, n := range []int{minLockRounds - 1, maxLockRounds + 1, 1<<31 - 1} {
		if _, err := unlockPKCS8(remake(n), []byte("fixture-pass")); !errors.Is(err, ErrKeyLocking) {
			t.Fatal(n, err)
		}
	}
}
