// SPDX-License-Identifier: Apache-2.0

package imagebuild

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/workload"
)

type quotaFixture struct {
	mu    sync.Mutex
	view  FolderQuotaView
	slots int
	q     *FolderQuota
}

func newQuotaFixture() *quotaFixture {
	f := &quotaFixture{view: FolderQuotaView{NodeLimit: workload.Resources{CPU: 4, Memory: 4}, TenantLimit: workload.Resources{CPU: 4, Memory: 4}, Slots: 4}}
	f.q = NewFolderQuota(func(string) (FolderQuotaView, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.view, nil
	}, func(_ context.Context, _ string, n int) (func(), bool, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.slots >= n {
			return nil, false, nil
		}
		f.slots++
		return func() {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.slots--
		}, true, nil
	})
	f.q.poll = 5 * time.Millisecond
	return f
}

func (f *quotaFixture) set(change func(*FolderQuotaView)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(&f.view)
}

func (f *quotaFixture) used() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.slots
}

type admission struct {
	release func()
	err     error
}

// ask starts one build and returns its first wait reason, or "" if admitted.
func (f *quotaFixture) ask(ctx context.Context, tenant string, size uint64) (<-chan admission, string) {
	out, reasons := make(chan admission, 1), make(chan string, 16)
	go func() {
		release, err := f.q.Acquire(ctx, tenant, workload.Resources{CPU: size, Memory: size}, time.Minute, func(r string) { reasons <- r })
		out <- admission{release, err}
	}()
	select {
	case r := <-reasons:
		return out, r
	case a := <-out:
		out <- a
		return out, ""
	}
}

func got(t *testing.T, c <-chan admission) admission {
	t.Helper()
	select {
	case a := <-c:
		return a
	case <-time.After(5 * time.Second):
		t.Fatal("the build was not answered")
		return admission{}
	}
}

func TestFolderQuotaGivesTheLastRoomOnce(t *testing.T) {
	f := newQuotaFixture()
	f.q.Ready()
	var wg sync.WaitGroup
	admitted := make(chan func(), 2)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	for _, tenant := range []string{"a", "b"} {
		wg.Go(func() {
			if release, err := f.q.Acquire(ctx, tenant, workload.Resources{CPU: 3, Memory: 3}, time.Minute, nil); err == nil {
				admitted <- release
			}
		})
	}
	wg.Wait()
	if len(admitted) != 1 || f.used() != 1 {
		t.Fatalf("admitted %d, slots %d", len(admitted), f.used())
	}
}

func TestFolderQuotaCancelLeavesNothingAndKeepsOrder(t *testing.T) {
	f := newQuotaFixture()
	f.q.Ready()
	first, _ := f.ask(context.Background(), "a", 3)
	one := got(t, first)
	ctx, cancel := context.WithCancel(context.Background())
	second, reason := f.ask(ctx, "a", 2)
	if reason != WaitTenant {
		t.Fatalf("reason %q", reason)
	}
	// It would fit, and still waits behind the earlier build of its tenant.
	third, reason := f.ask(context.Background(), "a", 1)
	if reason != WaitTurn {
		t.Fatalf("reason %q", reason)
	}
	cancel()
	if a := got(t, second); !errors.Is(a.err, context.Canceled) {
		t.Fatalf("cancelled build: %v", a.err)
	}
	last := got(t, third)
	if last.err != nil || f.used() != 2 {
		t.Fatalf("%v, slots %d", last.err, f.used())
	}
	one.release()
	last.release()
	last.release()
	if f.used() != 0 || len(f.q.held) != 0 || len(f.q.queue) != 0 {
		t.Fatalf("slots %d, held %d, queued %d", f.used(), len(f.q.held), len(f.q.queue))
	}
}

func TestFolderQuotaCountsLeftovers(t *testing.T) {
	f := newQuotaFixture()
	waiting, reason := f.ask(context.Background(), "a", 2)
	if reason != WaitLeftovers {
		t.Fatalf("reason %q", reason)
	}
	gone := f.q.Keep("b", workload.Resources{CPU: 3, Memory: 3}, errors.New("engine refused"))
	select {
	case a := <-waiting:
		t.Fatalf("admitted before Ready: %v", a.err)
	case <-time.After(30 * time.Millisecond):
	}
	f.q.Ready()
	select {
	case a := <-waiting:
		t.Fatalf("admitted beside a kept leftover: %v", a.err)
	case <-time.After(30 * time.Millisecond):
	}
	gone()
	if a := got(t, waiting); a.err != nil {
		t.Fatal(a.err)
	}
}

func TestFolderQuotaRefusalsAndChangesWhileRunning(t *testing.T) {
	f := newQuotaFixture()
	f.q.Ready()
	large, _ := f.ask(context.Background(), "a", 5)
	if a := got(t, large); !errors.Is(a.err, ErrBuildTooLarge) {
		t.Fatalf("too large: %v", a.err)
	}
	running, _ := f.ask(context.Background(), "a", 1)
	one := got(t, running)
	// An app admitted and a lowered concurrency touch only later builds.
	f.set(func(v *FolderQuotaView) { v.NodeUsed = workload.Resources{CPU: 4, Memory: 4} })
	next, reason := f.ask(context.Background(), "b", 1)
	if reason != WaitNode || f.used() != 1 {
		t.Fatalf("reason %q, slots %d", reason, f.used())
	}
	f.set(func(v *FolderQuotaView) { v.NodeUsed, v.Slots = workload.Resources{}, 1 })
	select {
	case a := <-next:
		t.Fatalf("admitted over the concurrency: %v", a.err)
	case <-time.After(30 * time.Millisecond):
	}
	one.release()
	if a := got(t, next); a.err != nil {
		t.Fatal(a.err)
	}
	// The wait has a stated limit.
	if _, err := f.q.Acquire(context.Background(), "a", workload.Resources{CPU: 1, Memory: 1}, 20*time.Millisecond, nil); !errors.Is(err, ErrBuildWait) {
		t.Fatalf("limit: %v", err)
	}
}

// A state that cannot be read now is waited for; a deleted build policy ends
// the wait.
func TestFolderQuotaWaitsForTheClusterState(t *testing.T) {
	one := workload.Resources{CPU: 1, Memory: 1}
	var fail error = errors.New("the cluster state is not current")
	q := NewFolderQuota(func(string) (FolderQuotaView, error) {
		return FolderQuotaView{NodeLimit: one, TenantLimit: one, Slots: 1}, fail
	}, func(context.Context, string, int) (func(), bool, error) { return func() {}, true, nil })
	q.poll = 5 * time.Millisecond
	q.Ready()
	var said []string
	release, err := q.Acquire(context.Background(), "shop", one, time.Minute, func(reason string) {
		said = append(said, reason)
		fail = nil
	})
	if err != nil || len(said) != 1 || said[0] != WaitState {
		t.Fatal(said, err)
	}
	release()
	fail = fmt.Errorf("%w: the tenant has no build policy", ErrInvalid)
	if _, err = q.Acquire(context.Background(), "shop", one, time.Minute, nil); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}
