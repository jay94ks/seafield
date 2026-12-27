// SPDX-License-Identifier: Apache-2.0

package clusterbackup

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
)

// Recipient is the one-time X25519 key the CLI makes for one backup request.
// Its public half goes into the signed cluster-backup operation, so the
// voter seals each secret item to exactly the key the administrator approved.
type Recipient struct{ private *ecdh.PrivateKey }

// NewRecipient makes a fresh one-time key.
func NewRecipient() (Recipient, error) {
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	return Recipient{k}, err
}

// Public is the key to name in the operation.
func (r Recipient) Public() [32]byte {
	var out [32]byte
	copy(out[:], r.private.PublicKey().Bytes())
	return out
}

// Private is the recipient's private key, for a backup file that keeps it so
// the items sealed to it can be opened at restore. The caller clears it.
func (r Recipient) Private() []byte { return r.private.Bytes() }

// KeptKey is what a backup file keeps of r for manifest m: the private key
// when the backup carries secret items, else 32 zero bytes. The caller clears it.
func (r Recipient) KeptKey(m Manifest) []byte {
	if m.SecretsSize == 0 {
		return make([]byte, 32)
	}
	return r.Private()
}

// RecipientFromPrivate rebuilds a Recipient from the bytes Private gave.
func RecipientFromPrivate(raw []byte) (Recipient, error) {
	k, err := ecdh.X25519().NewPrivateKey(raw)
	if err != nil {
		return Recipient{}, ErrBackup
	}
	return Recipient{k}, nil
}

// SealedKey is a 32-byte key (an item's data, or a volume package's data key)
// sealed to a Recipient.
type SealedKey struct {
	Ephemeral [32]byte
	Box       []byte
}

func sealKey(shared []byte, cluster [32]byte, operation string, recipient, ephemeral [32]byte) (cipher.AEAD, []byte, error) {
	info := append([]byte("sfc-cluster-backup-seal-1\x00"), cluster[:]...)
	info = append(info, recipient[:]...)
	info = append(info, ephemeral[:]...)
	info = append(info, operation...)
	key, err := hkdf.Key(sha256.New, shared, nil, string(info), 32)
	if err != nil {
		return nil, nil, err
	}
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, err
	}
	aead, err := cipher.NewGCM(block)
	return aead, info, err
}

// SealKey seals a 32-byte key to recipient for one operation. A fresh ephemeral
// key per call makes the zero nonce safe.
func SealKey(recipient [32]byte, cluster [32]byte, operation string, key []byte) (SealedKey, error) {
	pub, err := ecdh.X25519().NewPublicKey(recipient[:])
	if err != nil || len(key) != 32 {
		return SealedKey{}, ErrBackup
	}
	eph, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return SealedKey{}, err
	}
	shared, err := eph.ECDH(pub)
	if err != nil {
		return SealedKey{}, ErrBackup
	}
	defer clear(shared)
	var out SealedKey
	copy(out.Ephemeral[:], eph.PublicKey().Bytes())
	aead, info, err := sealKey(shared, cluster, operation, recipient, out.Ephemeral)
	if err != nil {
		return SealedKey{}, err
	}
	out.Box = aead.Seal(nil, make([]byte, aead.NonceSize()), key, info)
	return out, nil
}

// Open unseals the key sealed to r.
func (r Recipient) Open(cluster [32]byte, operation string, s SealedKey) ([]byte, error) {
	pub, err := ecdh.X25519().NewPublicKey(s.Ephemeral[:])
	if err != nil {
		return nil, ErrBackup
	}
	shared, err := r.private.ECDH(pub)
	if err != nil {
		return nil, ErrBackup
	}
	defer clear(shared)
	aead, info, err := sealKey(shared, cluster, operation, r.Public(), s.Ephemeral)
	if err != nil {
		return nil, ErrBackup
	}
	key, err := aead.Open(nil, make([]byte, aead.NonceSize()), s.Box, info)
	if err != nil || len(key) != 32 {
		return nil, ErrBackup
	}
	return key, nil
}
