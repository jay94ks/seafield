// SPDX-License-Identifier: Apache-2.0

package observability

import "sync"

// maxVerified bounds the verified-report set; a full set is emptied (cost
// only: the next Valid verifies again).
const maxVerified = 4096

// signatures remembers reports whose signature already verified. The key is
// the SHA-256 of the report's complete encoding (key, signature and every
// field), so a hit is exactly a report that verified before and any change
// to it, including the signature, is a miss. Valid ran an ed25519 verify per
// report per node-list query (lab 2026-12-14 jay1: edwards25519 in the
// leader's idle CPU top).
var signatures verifiedSet

type verifiedSet struct {
	mu sync.Mutex
	m  map[[32]byte]struct{}
}

func (v *verifiedSet) has(k [32]byte) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	_, ok := v.m[k]
	return ok
}

func (v *verifiedSet) add(k [32]byte) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.m == nil || len(v.m) >= maxVerified {
		v.m = make(map[[32]byte]struct{}, 64)
	}
	v.m[k] = struct{}{}
}
