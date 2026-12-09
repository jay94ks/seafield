// SPDX-License-Identifier: Apache-2.0

package store

import (
	"errors"
	"time"

	bolt "go.etcd.io/bbolt"
)

var bucketVaultPublic = []byte("vault-public-keys")

// VaultPublicKey is the public half of a key pair sfc-web generated into a
// Secret's key. Only the public key is kept; the private one went to the
// vault and is never stored here.
type VaultPublicKey struct {
	Kind   string    `json:"kind"` // ed25519, ecdsa, rsa
	Public string    `json:"public"`
	At     time.Time `json:"at"`
}

// VaultPublicKeys are the public keys of one Secret, as of its last write
// through the web.
type VaultPublicKeys struct {
	Realm  string                    `json:"realm"`
	Object string                    `json:"object"`
	Keys   map[string]VaultPublicKey `json:"keys"`
}

func vaultPublicKey(realm, object string) []byte { return []byte(realm + "\x00" + object) }

// SetVaultPublicKeys replaces the Secret's public keys after a published
// write: the write names the Secret's keys anew, so keys it did not
// generate have none. Empty keys removes the record.
func (s *Store) SetVaultPublicKeys(realm, object string, keys map[string]VaultPublicKey) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucketVaultPublic)
		if len(keys) == 0 {
			return b.Delete(vaultPublicKey(realm, object))
		}
		return putJSON(b, vaultPublicKey(realm, object), &VaultPublicKeys{Realm: realm, Object: object, Keys: keys})
	})
}

// GetVaultPublicKeys returns the Secret's public keys (empty when none).
func (s *Store) GetVaultPublicKeys(realm, object string) (*VaultPublicKeys, error) {
	out := &VaultPublicKeys{Realm: realm, Object: object}
	err := s.db.View(func(tx *bolt.Tx) error {
		return getJSON(tx.Bucket(bucketVaultPublic), vaultPublicKey(realm, object), out)
	})
	if errors.Is(err, ErrNotFound) {
		err = nil
	}
	if out.Keys == nil {
		out.Keys = map[string]VaultPublicKey{}
	}
	return out, err
}
