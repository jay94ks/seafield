// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"sync/atomic"
	"time"
)

// volumeIdleSafety bounds how long the volume work loop trusts an idle pass:
// past it, the next tick runs a full pass even if nothing moved.
const volumeIdleSafety = 30 * time.Second

type volumeWorkKey struct{}

// withVolumeWork counts, during one pass, the jobs this server had to look
// at and the local conditions it waited on (noteVolumeWork).
func withVolumeWork(ctx context.Context) (context.Context, *atomic.Int64) {
	n := new(atomic.Int64)
	return context.WithValue(ctx, volumeWorkKey{}, n), n
}

// noteVolumeWork marks the pass as having work: a job of this server passed
// a reconcile's filter, or the reconcile waited on something local.
func noteVolumeWork(ctx context.Context) {
	if n, _ := ctx.Value(volumeWorkKey{}).(*atomic.Int64); n != nil {
		n.Add(1)
	}
}

// volumeIdle remembers the last pass that found no work. Every job and its
// phase are in the Volumes book, so with no work for this server nothing can
// change until the Raft view does; the loop then skips decoding the book.
type volumeIdle struct {
	index uint64
	quiet bool
	at    time.Time
}

func (v *volumeIdle) skip(index uint64, now time.Time) bool {
	return v.quiet && index == v.index && now.Sub(v.at) < volumeIdleSafety
}

func (v *volumeIdle) passed(index uint64, quiet bool, now time.Time) {
	v.index, v.quiet, v.at = index, quiet, now
}
