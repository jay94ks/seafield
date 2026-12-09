// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"testing"
	"time"
)

// runLoop runs the body first only when asked, then on each tick or wake,
// and stops with its context.
func TestRunLoopStartTickWakeAndStop(t *testing.T) {
	for _, start := range []loopStart{loopAfterTick, loopRunFirst} {
		ctx, cancel := context.WithCancel(context.Background())
		wake := make(chan struct{})
		ran := make(chan struct{}, 8)
		done := make(chan struct{})
		go func() {
			runLoop(ctx, time.Hour, wake, start, func() { ran <- struct{}{} })
			close(done)
		}()
		if start == loopRunFirst {
			<-ran
		}
		select {
		case <-ran:
			t.Fatal("ran before a tick or wake", start)
		case <-time.After(50 * time.Millisecond):
		}
		wake <- struct{}{}
		<-ran
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("did not stop", start)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ran := make(chan struct{}, 8)
	go runLoop(ctx, 10*time.Millisecond, nil, loopAfterTick, func() { ran <- struct{}{} })
	<-ran
	<-ran
}
