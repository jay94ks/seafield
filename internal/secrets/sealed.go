// SPDX-License-Identifier: Apache-2.0

package secrets

// Sealed records: this file encrypts small private records with a key derived from a
// 32-byte data key that only the voters holding the item keep. Every record kind uses
// its own HKDF info, so keys of different kinds are independent.

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"errors"
)

// ErrSealed is the only error: callers must not learn why opening failed.
var ErrSealed = errors.New("sealed record unavailable")

const (
	sealNonceSize = 12
	sealTagSize   = 16
	// SealOverhead is the bytes SealRecord adds to the plain text.
	SealOverhead = sealNonceSize + sealTagSize
)

func sealAEAD(master, salt []byte, info string) (cipher.AEAD, error) {
	if len(master) != 32 || len(salt) == 0 || info == "" {
		return nil, ErrSealed
	}
	key, err := hkdf.Key(sha256.New, master, salt, info, 32)
	if err != nil {
		return nil, ErrSealed
	}
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, ErrSealed
	}
	return cipher.NewGCM(block)
}

// Seal returns nonce ‖ AES-256-GCM(K, plain, aad), where
// K = HKDF-SHA256(data key, salt, info).
func SealRecord(master, salt []byte, info string, plain, aad []byte) ([]byte, error) {
	if len(plain) == 0 {
		return nil, ErrSealed
	}
	a, err := sealAEAD(master, salt, info)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, sealNonceSize)
	if _, err = rand.Read(nonce); err != nil {
		return nil, ErrSealed
	}
	return a.Seal(nonce, nonce, plain, aad), nil
}

// Open reverses Seal. The caller clears the result.
func OpenRecord(master, salt []byte, info string, sealed, aad []byte) ([]byte, error) {
	if len(sealed) <= SealOverhead {
		return nil, ErrSealed
	}
	a, err := sealAEAD(master, salt, info)
	if err != nil {
		return nil, err
	}
	out, err := a.Open(nil, sealed[:sealNonceSize], sealed[sealNonceSize:], aad)
	if err != nil {
		return nil, ErrSealed
	}
	return out, nil
}
