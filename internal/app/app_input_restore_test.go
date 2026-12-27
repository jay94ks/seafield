// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"sync"
	"testing"
	"time"
)

// A read that hangs holds neither its caller nor a second round, and ends
// with its context.
func TestAHangingRestoreDoesNotHoldItsCaller(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	var q inputRestore
	started := make(chan time.Time, 1)
	hang := lostInput{[32]byte{1}, func(ctx context.Context) {
		deadline, _ := ctx.Deadline()
		started <- deadline
		<-ctx.Done()
	}}
	before := time.Now()
	q.start(ctx, &wg, []lostInput{hang})
	if deadline := <-started; deadline.Sub(before) > restoreAttemptLimit+time.Second {
		t.Fatal("the attempt has no limit of its own", deadline.Sub(before))
	}
	q.start(ctx, &wg, []lostInput{{[32]byte{2}, func(context.Context) { t.Error("a second round ran beside the first") }}})
	cancel()
	wg.Wait()
}

func TestARestoreIsNotTriedAgainAtOnce(t *testing.T) {
	var wg sync.WaitGroup
	var q inputRestore
	tries := 0
	lost := []lostInput{{[32]byte{1}, func(context.Context) { tries++ }}}
	for range 3 {
		q.start(context.Background(), &wg, lost)
		wg.Wait()
	}
	if tries != 1 {
		t.Fatal("tried", tries, "times")
	}
}
