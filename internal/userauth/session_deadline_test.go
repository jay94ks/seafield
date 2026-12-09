// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestSessionContextEndsAtItsDeadlineAndMovesWithARenewal(t *testing.T) {
	ctx, cancel := withSessionDeadline(context.Background(), time.Now().Add(50*time.Millisecond))
	defer cancel()
	if !ctx.Extend(time.Now().Add(300 * time.Millisecond)) {
		t.Fatal("extend")
	}
	// An earlier time never shortens it.
	ctx.Extend(time.Now())
	select {
	case <-ctx.Done():
		t.Fatal("ended before the extended deadline")
	case <-time.After(150 * time.Millisecond):
	}
	<-ctx.Done()
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) || ctx.Extend(time.Now().Add(time.Hour)) {
		t.Fatal("deadline end", ctx.Err())
	}
	// A child made from it ends with it.
	parent, stop := context.WithCancel(context.Background())
	ctx, cancel = withSessionDeadline(parent, time.Now().Add(time.Hour))
	defer cancel()
	child, done := context.WithCancel(ctx)
	defer done()
	stop()
	<-child.Done()
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatal("parent end", ctx.Err())
	}
}
