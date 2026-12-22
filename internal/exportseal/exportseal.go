// SPDX-License-Identifier: Apache-2.0

// Package exportseal is the one-recipient envelope that carries a secret value
// or a certificate key from the old cluster to the new one inside an export
// bundle (devel next-version/export-import.md section 6). The exporter has
// just opened the value with the old master key; it seals it here to the new
// cluster's import public key before anything is written, so the plaintext
// never reaches the bundle, a file or a log. The importer opens it with the
// private key that lives only in the importing leader's memory.
//
// Box: a fresh X25519 key per box, HKDF-SHA256 over the shared secret (salt =
// both public keys), AES-256-GCM with the caller's associated data (what the
// box is for). The export bundle binds kind, old ID, the SHA-256 of the item's
// compact Data, the bundle ID and the recipient public key (exportbundle.AAD),
// so a box cannot be moved to another item, bundle or recipient, nor kept under
// changed Data. Every failure to open (wrong key, wrong
// associated data, a changed byte, a short box) is the same error.
package exportseal

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
)

// ErrOpen is every failure to open a box. It says nothing about which check
// failed.
var ErrOpen = errors.New("exportseal: the box does not open with this key and context")

// ErrSeal is a failure to seal (a bad recipient key or no randomness).
var ErrSeal = errors.New("exportseal: cannot seal to this recipient")

const (
	version   = 1
	keySize   = 32
	nonceSize = 12
	// MaxPlaintext bounds one box: a secret value or a certificate key.
	MaxPlaintext = 1 << 20
)

// PrivateKey is the importer's receiving key; it lives in memory only.
type PrivateKey struct{ k *ecdh.PrivateKey }

// GenerateKey makes a receiving key pair and returns its public half.
func GenerateKey() (public [keySize]byte, private *PrivateKey, err error) {
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return public, nil, err
	}
	copy(public[:], k.PublicKey().Bytes())
	return public, &PrivateKey{k}, nil
}

// PrivateKeyFromBytes makes a receiving key from 32 private key bytes (a node
// derives its seal key from its installation seed; see internal/nodeseal).
func PrivateKeyFromBytes(b []byte) (*PrivateKey, error) {
	k, err := ecdh.X25519().NewPrivateKey(b)
	if err != nil {
		return nil, ErrSeal
	}
	return &PrivateKey{k}, nil
}

// Public is the key's public half.
func (p *PrivateKey) Public() (public [keySize]byte) {
	copy(public[:], p.k.PublicKey().Bytes())
	return public
}

func deriveKey(shared, ephemeral, recipient []byte) ([]byte, error) {
	salt := append(append([]byte{}, ephemeral...), recipient...)
	return hkdf.Key(sha256.New, shared, salt, "seafield exportseal v1", keySize)
}

// Seal encrypts plaintext to recipient, bound to aad. The box is
// version(1) | ephemeral public key(32) | nonce(12) | ciphertext+tag.
func Seal(recipient [keySize]byte, aad, plaintext []byte) ([]byte, error) {
	if len(plaintext) > MaxPlaintext {
		return nil, ErrSeal
	}
	pub, err := ecdh.X25519().NewPublicKey(recipient[:])
	if err != nil {
		return nil, ErrSeal
	}
	eph, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, ErrSeal
	}
	shared, err := eph.ECDH(pub)
	if err != nil {
		return nil, ErrSeal
	}
	key, err := deriveKey(shared, eph.PublicKey().Bytes(), recipient[:])
	clear(shared)
	if err != nil {
		return nil, ErrSeal
	}
	defer clear(key)
	gcm, err := newGCM(key)
	if err != nil {
		return nil, ErrSeal
	}
	out := make([]byte, 0, 1+keySize+nonceSize+len(plaintext)+gcm.Overhead())
	out = append(out, version)
	out = append(out, eph.PublicKey().Bytes()...)
	nonce := make([]byte, nonceSize)
	if _, err = rand.Read(nonce); err != nil {
		return nil, ErrSeal
	}
	out = append(out, nonce...)
	return gcm.Seal(out, nonce, plaintext, aadOf(aad, out[1:1+keySize])), nil
}

// Open decrypts box with private under the same aad. The plaintext is the
// caller's to clear.
func Open(private *PrivateKey, aad, box []byte) ([]byte, error) {
	if private == nil || private.k == nil || len(box) < 1+keySize+nonceSize+16 || box[0] != version || len(box) > MaxPlaintext+1+keySize+nonceSize+16 {
		return nil, ErrOpen
	}
	eph, err := ecdh.X25519().NewPublicKey(box[1 : 1+keySize])
	if err != nil {
		return nil, ErrOpen
	}
	shared, err := private.k.ECDH(eph)
	if err != nil {
		return nil, ErrOpen
	}
	key, err := deriveKey(shared, box[1:1+keySize], private.k.PublicKey().Bytes())
	clear(shared)
	if err != nil {
		return nil, ErrOpen
	}
	defer clear(key)
	gcm, err := newGCM(key)
	if err != nil {
		return nil, ErrOpen
	}
	plain, err := gcm.Open(nil, box[1+keySize:1+keySize+nonceSize], box[1+keySize+nonceSize:], aadOf(aad, box[1:1+keySize]))
	if err != nil {
		return nil, ErrOpen
	}
	return plain, nil
}

// Destroy drops the key (the importer calls it when the import ends). Go's
// ecdh keys cannot be zeroed in memory: this only drops the reference, so the
// key's lifetime is the import and the process's memory protection.
func (p *PrivateKey) Destroy() { p.k = nil }

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// aadOf binds the box's ephemeral key to the caller's context.
func aadOf(aad, ephemeral []byte) []byte {
	return append(append([]byte{version}, ephemeral...), aad...)
}

// Fingerprint is the short identity of a receiving key the importing cluster
// shows and the exporting side confirms: the first 16 bytes of the key's
// SHA-256, in hex.
func Fingerprint(public [keySize]byte) string {
	sum := sha256.Sum256(public[:])
	return hex.EncodeToString(sum[:16])
}

// DeriveKey makes the importer's receiving key from material the importing
// cluster's voters all hold (its master key) and the key's epoch, so every
// voter derives the same key and none stores it. A different epoch or cluster
// gives an unrelated key. The caller destroys the result when done.
func DeriveKey(secret []byte, cluster [32]byte, epoch uint64) (*PrivateKey, error) {
	if len(secret) < 16 || epoch == 0 {
		return nil, ErrSeal
	}
	info := make([]byte, 0, len("exportseal-import-key-1\x00")+32+8)
	info = append(info, "exportseal-import-key-1\x00"...)
	info = append(info, cluster[:]...)
	info = append(info, byte(epoch>>56), byte(epoch>>48), byte(epoch>>40), byte(epoch>>32), byte(epoch>>24), byte(epoch>>16), byte(epoch>>8), byte(epoch))
	raw, err := hkdf.Key(sha256.New, secret, nil, string(info), keySize)
	if err != nil {
		return nil, ErrSeal
	}
	defer clear(raw)
	k, err := ecdh.X25519().NewPrivateKey(raw)
	if err != nil {
		return nil, ErrSeal
	}
	return &PrivateKey{k}, nil
}
