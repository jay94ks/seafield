// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"crypto/sha256"
	"sync"
	"sync/atomic"
)

// A plan is validated again by every report that touches its execution
// (Execution validation decodes the plan's canonical bytes each time). The
// verdict of canonical bytes never changes, so ValidateBlueprint remembers the
// digests it has accepted: a repeated check costs one hash, not a decode of
// the whole plan (profile 2026-12-19: 17% of an observe under -race).
//
// Only acceptance is cached, and only by the SHA-256 of the exact bytes, so
// a refused or altered plan is always decoded and refused again. The cache is
// bounded; the oldest digest goes first.
const validBlueprintKeep = 256

var validBlueprints struct {
	sync.Mutex
	seen  map[[32]byte]struct{}
	order [][32]byte
}

// blueprintDecodes counts the full decodes ValidateBlueprint ran (tests).
var blueprintDecodes atomic.Uint64

// ValidateBlueprint reports whether raw is a valid canonical plan, as
// DecodeBlueprint would, without returning it.
func ValidateBlueprint(raw []byte) error {
	digest := sha256.Sum256(raw)
	validBlueprints.Lock()
	_, ok := validBlueprints.seen[digest]
	validBlueprints.Unlock()
	if ok {
		return nil
	}
	blueprintDecodes.Add(1)
	if _, err := DecodeBlueprint(raw); err != nil {
		return err
	}
	validBlueprints.Lock()
	defer validBlueprints.Unlock()
	if validBlueprints.seen == nil {
		validBlueprints.seen = map[[32]byte]struct{}{}
	}
	if _, ok := validBlueprints.seen[digest]; !ok {
		validBlueprints.seen[digest] = struct{}{}
		validBlueprints.order = append(validBlueprints.order, digest)
		for len(validBlueprints.order) > validBlueprintKeep {
			delete(validBlueprints.seen, validBlueprints.order[0])
			validBlueprints.order = validBlueprints.order[1:]
		}
	}
	return nil
}
