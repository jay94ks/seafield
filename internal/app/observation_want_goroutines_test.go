// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"runtime"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/topiclast"
)

// Releasing a want must not park a goroutine for the linger time: queries
// churn wants several times a second and 150 s of sleepers piled up (525
// goroutines on the leader after 13 h).
func TestObservationWantReleaseHoldsNoGoroutine(t *testing.T) {
	o := &observationTopics{interest: map[string]int{}, kick: make(chan struct{}, 1), round: make(chan struct{})}
	o.cache = topiclast.NewCache(func(context.Context, string, sfcp.SubscribeOptions) (topiclast.Sub, []uint8, error) {
		return nil, nil, errors.New("no peer")
	}, topiclast.CacheOptions{Linger: observationLinger})
	base := runtime.NumGoroutine()
	for i := 0; i < 2000; i++ {
		o.want(false)()
	}
	time.Sleep(50 * time.Millisecond)
	if got := runtime.NumGoroutine(); got > base+20 {
		t.Fatalf("goroutines %d after 2000 want/release, base %d", got, base)
	}
	o.mu.Lock()
	local := o.local
	o.mu.Unlock()
	if local != 2000 {
		t.Fatalf("local readers %d, want 2000 lingering", local)
	}
}
