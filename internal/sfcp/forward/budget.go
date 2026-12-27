// SPDX-License-Identifier: Apache-2.0

package forward

import "sync"

// minWindow is always allowed to a connection, so a full budget slows
// connections down and never refuses one.
const minWindow = 16 << 10

// Budget bounds what all connections sharing it are allowed to send and have
// not yet been read: the memory a node can be made to hold.
type Budget struct {
	mu          sync.Mutex
	limit, used int64
}

// NewBudget returns a budget of limit bytes.
func NewBudget(limit int64) *Budget { return &Budget{limit: limit} }

// take reserves up to want bytes and returns what it reserved, never less
// than floor.
func (b *Budget) take(want, floor int64) int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	got := max(min(want, b.limit-b.used), floor)
	b.used += got
	return got
}

func (b *Budget) give(n int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.used -= n
}

// Limit is the number of bytes the budget was made with.
func (b *Budget) Limit() int64 { return b.limit }

// Used is the number of bytes reserved now.
func (b *Budget) Used() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.used
}
