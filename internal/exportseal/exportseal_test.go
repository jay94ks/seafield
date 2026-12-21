// SPDX-License-Identifier: Apache-2.0

package exportseal

import (
	"bytes"
	"errors"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	pub, priv, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	if priv.Public() != pub {
		t.Fatal("public half differs")
	}
	secret := []byte("correct horse battery staple")
	box, err := Seal(pub, []byte("secret|old-id|cluster|digest"), secret)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(box, secret) {
		t.Fatal("the box holds the plaintext")
	}
	got, err := Open(priv, []byte("secret|old-id|cluster|digest"), box)
	if err != nil || !bytes.Equal(got, secret) {
		t.Fatal("round trip", err)
	}
	// Two boxes of one value differ (fresh key and nonce).
	box2, _ := Seal(pub, []byte("secret|old-id|cluster|digest"), secret)
	if bytes.Equal(box, box2) {
		t.Fatal("a box repeated")
	}
	// Empty and large values work.
	for _, n := range []int{0, 1, 64 << 10} {
		b, err := Seal(pub, nil, make([]byte, n))
		if err != nil {
			t.Fatal(err)
		}
		if p, err := Open(priv, nil, b); err != nil || len(p) != n {
			t.Fatal("size", n, err)
		}
	}
}

// Every way a box fails to open is the one error.
func TestOpenFailuresAreIndistinguishable(t *testing.T) {
	pub, priv, _ := GenerateKey()
	_, other, _ := GenerateKey()
	aad := []byte("cert|old|cluster|chain")
	box, _ := Seal(pub, aad, []byte("key bytes"))
	cases := map[string]func() ([]byte, error){
		"wrong recipient": func() ([]byte, error) { return Open(other, aad, box) },
		"wrong context":   func() ([]byte, error) { return Open(priv, []byte("cert|other|cluster|chain"), box) },
		"nil key":         func() ([]byte, error) { return Open(nil, aad, box) },
		"short box":       func() ([]byte, error) { return Open(priv, aad, box[:20]) },
		"unknown version": func() ([]byte, error) { b := append([]byte{}, box...); b[0] = 9; return Open(priv, aad, b) },
		"destroyed key":   func() ([]byte, error) { p := *priv; p.Destroy(); return Open(&p, aad, box) },
		"truncated":       func() ([]byte, error) { return Open(priv, aad, box[:len(box)-1]) },
		"appended":        func() ([]byte, error) { return Open(priv, aad, append(append([]byte{}, box...), 0)) },
	}
	for i := range box { // every single byte changed
		i := i
		cases[string(rune('A'+i%26))+"-flip-"+itoa(i)] = func() ([]byte, error) {
			b := append([]byte{}, box...)
			b[i] ^= 1
			return Open(priv, aad, b)
		}
	}
	for name, run := range cases {
		if p, err := run(); !errors.Is(err, ErrOpen) || p != nil || err != ErrOpen {
			t.Fatal(name, "opened or gave a different error:", err)
		}
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for ; i > 0; i /= 10 {
		b = append([]byte{byte('0' + i%10)}, b...)
	}
	return string(b)
}

func TestSealRefusesABadRecipientAndATooLargeValue(t *testing.T) {
	if _, err := Seal([32]byte{}, nil, []byte("x")); !errors.Is(err, ErrSeal) {
		t.Fatal("the all-zero (low order) key was accepted", err)
	}
	pub, _, _ := GenerateKey()
	if _, err := Seal(pub, nil, make([]byte, MaxPlaintext+1)); !errors.Is(err, ErrSeal) {
		t.Fatal("an oversized value was sealed")
	}
}
