// SPDX-License-Identifier: Apache-2.0

package nodeseal

import (
	"bytes"
	"encoding/binary"

	"github.com/jay94ks/seafield/internal/exportseal"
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

// Copied counts what CopyFrom did, by item kind.
type Copied struct {
	// Copied is the items written to the target, Present the ones the target
	// already had (never replaced), Lost the boxes that open under no key this
	// node has for the source (they stay missing like any other missing item).
	Copied, Present, Lost map[string]int
}

// CopyFrom carries a predecessor identity's items into this store, which belongs
// to its successor: boxes of the sealed kinds are opened with from (the
// predecessor's seal key, nil when its seed is gone) and sealed to to, items of
// the plain kinds are copied as they are. An item the target already holds is
// skipped and never replaced, so a rerun after an interruption finishes the
// rest and never undoes a later prune. Every written item is read back before
// the next one. The source is not changed. Values and keys are never logged:
// the result only counts.
func (s BoltStore) CopyFrom(src BoltStore, from, to *Key, sealed, plain []string) (Copied, error) {
	out := Copied{Copied: map[string]int{}, Present: map[string]int{}, Lost: map[string]int{}}
	for _, kind := range sealed {
		for _, it := range src.List(kind) {
			if _, ok := s.Get(it); ok {
				out.Present[kind]++
				continue
			}
			box, ok := src.Get(it)
			if !ok {
				continue
			}
			var opened []byte
			if from != nil {
				if p, e := exportseal.Open(from.private, AAD(it, from.public, from.public), box); e == nil {
					opened = p
				}
			}
			if opened == nil {
				out.Lost[kind]++
				continue
			}
			sealedBox, e := exportseal.Seal(to.public, AAD(it, to.public, to.public), opened)
			clear(opened)
			if e != nil {
				return out, e
			}
			if e := s.Put(it, sealedBox); e != nil {
				return out, e
			}
			check, ok := s.Get(it)
			if !ok {
				return out, ErrIncomplete
			}
			back, e := exportseal.Open(to.private, AAD(it, to.public, to.public), check)
			if e != nil {
				return out, ErrIncomplete
			}
			clear(back)
			out.Copied[kind]++
		}
	}
	for _, kind := range plain {
		for _, it := range src.List(kind) {
			if _, ok := s.Get(it); ok {
				out.Present[kind]++
				continue
			}
			v, ok := src.Get(it)
			if !ok {
				continue
			}
			if e := s.Put(it, v); e != nil {
				return out, e
			}
			if got, ok := s.Get(it); !ok || !bytes.Equal(got, v) {
				return out, ErrIncomplete
			}
			out.Copied[kind]++
		}
	}
	return out, nil
}
