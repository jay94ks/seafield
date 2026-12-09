// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"errors"
	"testing"
	"time"
)

func granted(t *testing.T, b *jsBudget, tenant string, max int, memory int64) func() {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	release, err := b.acquire(ctx, tenant, max, memory)
	if err != nil {
		t.Fatal("not granted", tenant, err)
	}
	return release
}

func blocked(t *testing.T, b *jsBudget, tenant string, max int, memory int64) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := b.acquire(ctx, tenant, max, memory); !errors.Is(err, ErrJavaScriptBusy) {
		t.Fatal("granted past the budget", tenant, err)
	}
}

// The node budget bounds runs and memory across tenants; a tenant's own
// MaxConcurrent holds only that tenant; a waiter that gives up leaves no
// charge behind; a release lets the next run in.
func TestJavaScriptBudget(t *testing.T) {
	b := newJSBudget(2, 256<<20)
	a1 := granted(t, b, "a", 1, 64<<20)
	blocked(t, b, "a", 1, 16<<20) // tenant a is at its MaxConcurrent
	b1 := granted(t, b, "b", 4, 64<<20)
	blocked(t, b, "c", 4, 16<<20) // two runs: the node is full
	a1()
	a1()                           // a second release changes nothing
	blocked(t, b, "c", 4, 200<<20) // fits a slot, not the memory
	c1 := granted(t, b, "c", 4, 64<<20)
	b1()
	c1()
	if b.runs != 0 || b.bytes != 0 || len(b.tenants) != 0 || len(b.queue) != 0 {
		t.Fatal("budget left charged", b.runs, b.bytes, b.tenants, len(b.queue))
	}
	// A run larger than the whole budget still runs, alone.
	big := granted(t, b, "a", 1, 1<<30)
	blocked(t, b, "b", 1, 16<<20)
	big()
}

// A waiter held by the node keeps its place: a smaller run behind it does
// not overtake it.
func TestJavaScriptBudgetKeepsOrder(t *testing.T) {
	b := newJSBudget(4, 256<<20)
	first := granted(t, b, "a", 4, 128<<20)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	got := make(chan func(), 1)
	go func() {
		release, err := b.acquire(ctx, "b", 4, 200<<20)
		if err != nil {
			got <- nil
			return
		}
		got <- release
	}()
	for {
		b.mu.Lock()
		n := len(b.queue)
		b.mu.Unlock()
		if n == 1 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	blocked(t, b, "c", 4, 16<<20)
	first()
	release := <-got
	if release == nil {
		t.Fatal("large waiter starved")
	}
	release()
}
