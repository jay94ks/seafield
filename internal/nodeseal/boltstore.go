// SPDX-License-Identifier: Apache-2.0

package nodeseal

import (
	"bytes"
	"encoding/binary"

	"github.com/jay94ks/seafield/internal/storage"
	bolt "go.etcd.io/bbolt"
)

var boltBucket = []byte("node-seal-1")

// BoltStore keeps a node's sealed items in its local bbolt database. Every
// value is a box sealed to this node's own key; the database holds no plaintext
// and no key.
type BoltStore struct{ DB *storage.DB }

func itemKey(it Item) []byte {
	k := make([]byte, 0, len(it.Kind)+len(it.ID)+10)
	k = append(k, it.Kind...)
	k = append(k, 0)
	k = append(k, it.ID...)
	k = append(k, 0)
	return binary.BigEndian.AppendUint64(k, it.Revision)
}

func (s BoltStore) Get(it Item) ([]byte, bool) {
	var out []byte
	_ = s.DB.View(func(tx *bolt.Tx) error {
		if b := tx.Bucket(boltBucket); b != nil {
			if v := b.Get(itemKey(it)); v != nil {
				out = bytes.Clone(v)
			}
		}
		return nil
	})
	return out, out != nil
}

func (s BoltStore) Put(it Item, box []byte) error {
	return s.DB.Update(func(tx *bolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists(boltBucket)
		if err != nil {
			return err
		}
		return b.Put(itemKey(it), box)
	})
}

// Delete drops one item (a revision that left the committed state).
func (s BoltStore) Delete(it Item) error {
	return s.DB.Update(func(tx *bolt.Tx) error {
		if b := tx.Bucket(boltBucket); b != nil {
			return b.Delete(itemKey(it))
		}
		return nil
	})
}

// List is every stored item of a kind, in key order.
func (s BoltStore) List(kind string) []Item {
	var out []Item
	prefix := append([]byte(kind), 0)
	_ = s.DB.View(func(tx *bolt.Tx) error {
		b := tx.Bucket(boltBucket)
		if b == nil {
			return nil
		}
		c := b.Cursor()
		for k, _ := c.Seek(prefix); k != nil && bytes.HasPrefix(k, prefix); k, _ = c.Next() {
			rest := k[len(prefix):]
			i := bytes.IndexByte(rest, 0)
			if i < 0 || len(rest)-i-1 != 8 {
				continue
			}
			out = append(out, Item{Kind: kind, ID: string(rest[:i]), Revision: binary.BigEndian.Uint64(rest[i+1:])})
		}
		return nil
	})
	return out
}
