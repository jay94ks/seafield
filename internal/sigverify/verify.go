// SPDX-License-Identifier: Apache-2.0

// Package sigverify verifies Ed25519 signatures and remembers the ones that
// were valid. The same signed records (vault observations, user operations,
// sessions, storage root facts) are decoded and checked again on every read
// of the state; a remembered success skips the curve arithmetic for them.
//
// Only successes are kept. A failure is verified again every time, so a
// cache can never turn a bad signature into a good one: a hit needs the
// exact public key, the exact signature and the SHA-256 of the exact message
// of an earlier successful ed25519.Verify.
package sigverify

import (
	"container/list"
	"crypto/ed25519"
	"crypto/sha256"
	"sync"
)

// entries bounds the remembered successes. An idle lab cluster keeps a few
// hundred distinct signatures in its state; each entry costs about 250 bytes.
const entries = 2048

type key struct {
	pub    [ed25519.PublicKeySize]byte
	digest [sha256.Size]byte
	sig    [ed25519.SignatureSize]byte
}

type cache struct {
	mu    sync.Mutex
	max   int
	order *list.List // front is most recently used; values are key
	items map[key]*list.Element
	hits  uint64
	miss  uint64
}

func newCache(max int) *cache {
	return &cache{max: max, order: list.New(), items: map[key]*list.Element{}}
}

var shared = newCache(entries)

// Ed25519 reports whether sig is pub's valid signature of message. It
// returns exactly what ed25519.Verify returns, and panics where it panics.
func Ed25519(pub ed25519.PublicKey, message, sig []byte) bool {
	return shared.verify(pub, message, sig)
}

// Stats returns remembered hits and verified misses since start, and how
// many successes are remembered now. A miss count that keeps growing on an
// idle node while entries sits at the bound means the bound is too small.
func Stats() (hits, misses uint64, remembered int) {
	shared.mu.Lock()
	defer shared.mu.Unlock()
	return shared.hits, shared.miss, shared.order.Len()
}

func (c *cache) verify(pub ed25519.PublicKey, message, sig []byte) bool {
	if len(pub) != ed25519.PublicKeySize || len(sig) != ed25519.SignatureSize {
		return ed25519.Verify(pub, message, sig)
	}
	var k key
	copy(k.pub[:], pub)
	copy(k.sig[:], sig)
	k.digest = sha256.Sum256(message)
	c.mu.Lock()
	if e, ok := c.items[k]; ok {
		c.order.MoveToFront(e)
		c.hits++
		c.mu.Unlock()
		return true
	}
	c.miss++
	c.mu.Unlock()
	if !ed25519.Verify(pub, message, sig) {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.items[k]; ok {
		c.order.MoveToFront(e)
		return true
	}
	c.items[k] = c.order.PushFront(k)
	for c.order.Len() > c.max {
		old := c.order.Back()
		c.order.Remove(old)
		delete(c.items, old.Value.(key))
	}
	return true
}
