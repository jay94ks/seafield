// SPDX-License-Identifier: Apache-2.0

package nodeseal

import (
	"bytes"
	"slices"
)

// Candidate is a node the item's kind says should hold it by its role (a voter,
// a gateway of the domain, the node a volume lives on).
type Candidate struct {
	Node    [32]byte // the node identity key
	HasSeal bool     // its member entry publishes a seal key for that identity
}

// Floor is the fewest holders an item may have while a node is taken away: 2,
// or 3 when three or more nodes qualify, and no more than there are. It is 0
// when nobody qualifies.
func Floor(candidates int) int {
	switch {
	case candidates >= 3:
		return 3
	default:
		return max(candidates, 0)
	}
}

// Holders are the candidates that have published a seal key, in key order; the
// others are skipped (a node nobody can seal to is never chosen) and returned
// in skipped so the caller can say why once per change. The result is a pure
// function of the committed view.
func Holders(candidates []Candidate) (holders, skipped [][32]byte) {
	for _, c := range candidates {
		if c.HasSeal {
			holders = append(holders, c.Node)
		} else {
			skipped = append(skipped, c.Node)
		}
	}
	cmp := func(a, b [32]byte) int { return bytes.Compare(a[:], b[:]) }
	slices.SortFunc(holders, cmp)
	slices.SortFunc(skipped, cmp)
	holders, skipped = slices.CompactFunc(holders, func(a, b [32]byte) bool { return a == b }), slices.CompactFunc(skipped, func(a, b [32]byte) bool { return a == b })
	return holders, skipped
}

// CanRemove reports whether a holder may leave (be removed, deleted, taken off
// the gateway role) while `have` nodes hold the item and `candidates` nodes
// qualify to hold it now: afterwards the remaining holders must still reach the
// floor for the remaining candidates. Otherwise the removal waits until another
// node has received a copy.
func CanRemove(have, candidates int) bool { return have-1 >= Floor(candidates-1) }
