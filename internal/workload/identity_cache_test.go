// SPDX-License-Identifier: Apache-2.0

package workload

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/moby/moby/api/types/container"
)

// identityCacheFixture is the NetworkIdentity fixture with the event feed
// connected and a counter of the engine's container inspections.
func identityCacheFixture(t *testing.T) (*Manager, *startFixture, *atomic.Int64) {
	t.Helper()
	m, f := networkIdentityFixture(t)
	var inspects atomic.Int64
	f.onInspect = func() error { inspects.Add(1); return nil }
	m.SetIdentityEvents(true)
	return m, f, &inspects
}

func ask(t *testing.T, m *Manager) (string, bool, error) {
	t.Helper()
	return m.CachedNetworkIdentity(context.Background(), "task", 1)
}

func TestIdentityIsReusedWhileNothingChanged(t *testing.T) {
	m, f, inspects := identityCacheFixture(t)
	id, running, err := ask(t, m)
	if err != nil || !running || id != f.native.ID {
		t.Fatal(id, running, err)
	}
	first := inspects.Load()
	if first == 0 {
		t.Fatal("the first question did not ask the engine")
	}
	for i := 0; i < 5; i++ {
		if got, running, err := ask(t, m); err != nil || !running || got != id {
			t.Fatal("a repeated question was answered differently", got, running, err)
		}
	}
	if inspects.Load() != first {
		t.Fatalf("repeated questions asked the engine again: %d -> %d inspections", first, inspects.Load())
	}
}

func TestIdentityNeedsTheEventFeed(t *testing.T) {
	m, _, inspects := identityCacheFixture(t)
	m.SetIdentityEvents(false)
	_, _, _ = ask(t, m)
	first := inspects.Load()
	_, _, _ = ask(t, m)
	if inspects.Load() == first {
		t.Fatal("answered from memory without the engine's event feed")
	}
	m.SetIdentityEvents(true)
	_, _, _ = ask(t, m)
	again := inspects.Load()
	m.SetIdentityEvents(false)
	m.SetIdentityEvents(true)
	_, _, _ = ask(t, m)
	if inspects.Load() == again {
		t.Fatal("an answer outlived a lost feed")
	}
}

func TestIdentityDroppedWhenTheContainerRestarts(t *testing.T) {
	m, f, _ := identityCacheFixture(t)
	if _, running, err := ask(t, m); err != nil || !running {
		t.Fatal(running, err)
	}
	// The same container stops (and the engine says so): the next answer is
	// the engine's, not the one from before.
	f.native.State.Running, f.native.State.Status = false, container.StateExited
	m.IdentityChanged("task")
	if _, running, err := ask(t, m); err != nil || running {
		t.Fatal("a stopped container still answered as running", running, err)
	}
	// It starts again: a refusal was not kept, so it answers at once.
	f.native.State.Running, f.native.State.Status = true, container.StateRunning
	m.IdentityChanged("task")
	if id, running, err := ask(t, m); err != nil || !running || id != f.native.ID {
		t.Fatal("a restarted container was not answered", running, err)
	}
}

func TestIdentityDroppedWhenTheAddressIsReused(t *testing.T) {
	m, f, _ := identityCacheFixture(t)
	if _, running, err := ask(t, m); err != nil || !running {
		t.Fatal(running, err)
	}
	// Another container now holds the address: the engine's view of the
	// task's container no longer matches, and the event dropped the answer.
	f.native.NetworkSettings.Networks["fixture-bridge"].IPAddress = netip.MustParseAddr("192.0.2.99")
	m.IdentityChanged("task")
	if _, running, err := ask(t, m); err == nil || running {
		t.Fatal("an address held by another container answered as the old one", running, err)
	}
	// Refused answers are not kept: when the engine agrees again it answers.
	f.native.NetworkSettings.Networks["fixture-bridge"].IPAddress = netip.MustParseAddr("192.0.2.2")
}

func TestIdentityDroppedWhenANetworkChanges(t *testing.T) {
	m, f, inspects := identityCacheFixture(t)
	_, _, _ = ask(t, m)
	first := inspects.Load()
	f.native.State.Running, f.native.State.Status = false, container.StateExited
	m.IdentityChanged("") // a network event names no task
	if _, running, err := ask(t, m); err != nil || running || inspects.Load() == first {
		t.Fatal("a network event did not drop the answer", running, err)
	}
}

func TestIdentityEventOfAnotherTaskKeepsTheAnswer(t *testing.T) {
	m, _, inspects := identityCacheFixture(t)
	_, _, _ = ask(t, m)
	first := inspects.Load()
	m.IdentityChanged("other-task")
	_, _, _ = ask(t, m)
	if inspects.Load() != first {
		t.Fatal("an event of another task dropped this task's answer")
	}
}

func TestIdentityExpiresWithoutAnEvent(t *testing.T) {
	m, _, inspects := identityCacheFixture(t)
	_, _, _ = ask(t, m)
	first := inspects.Load()
	m.identities.mu.Lock()
	e := m.identities.items["task"]
	e.at = e.at.Add(-2 * identityCacheTTL)
	m.identities.items["task"] = e
	m.identities.mu.Unlock()
	_, _, _ = ask(t, m)
	if inspects.Load() == first {
		t.Fatal("an answer older than the bound was used")
	}
}

func TestIdentityNeverBorrowsAnotherJournalState(t *testing.T) {
	m, _, _ := identityCacheFixture(t)
	if _, running, err := ask(t, m); err != nil || !running {
		t.Fatal(running, err)
	}
	// The journal is read again for every question: another generation is
	// refused whatever the cache holds.
	if _, _, err := m.NetworkIdentity(context.Background(), "task", 2); !errors.Is(err, reconcile.ErrPending) {
		t.Fatal("another generation answered from memory", err)
	}
}

func TestIdentityRefusalIsNotKept(t *testing.T) {
	m, f, _ := identityCacheFixture(t)
	f.native.Config.Labels["org.sfc.owner"] = "foreign"
	if _, running, err := ask(t, m); err == nil || running {
		t.Fatal("foreign native state admitted", running, err)
	}
	f.native.Config.Labels["org.sfc.owner"] = "owner"
	if id, running, err := ask(t, m); err != nil || !running || id != f.native.ID {
		t.Fatal("a refusal outlived the engine's change", id, running, err)
	}
}

func TestIdentityOneEngineCheckServesConcurrentQuestions(t *testing.T) {
	m, f, inspects := identityCacheFixture(t)
	release := make(chan struct{})
	entered := make(chan struct{}, 1)
	f.onInspect = func() error {
		inspects.Add(1)
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
		return nil
	}
	var wg sync.WaitGroup
	results := make([]string, 8)
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id, running, err := m.CachedNetworkIdentity(context.Background(), "task", 1)
			if err == nil && running {
				results[i] = id
			}
		}()
	}
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("no question reached the engine")
	}
	time.Sleep(100 * time.Millisecond)
	close(release)
	wg.Wait()
	if n := inspects.Load(); n != 1 {
		t.Fatalf("%d engine checks for 8 concurrent questions", n)
	}
	for i, id := range results {
		if id != f.native.ID {
			t.Fatal("question", i, "was not answered", id)
		}
	}
}

func TestIdentityAfterAnEventDoesNotJoinAnEarlierCheck(t *testing.T) {
	m, f, inspects := identityCacheFixture(t)
	release := make(chan struct{})
	entered := make(chan struct{}, 2)
	f.onInspect = func() error {
		inspects.Add(1)
		entered <- struct{}{}
		if inspects.Load() == 1 {
			<-release
		}
		return nil
	}
	first := make(chan struct{})
	go func() {
		defer close(first)
		_, _, _ = ask(t, m)
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the first check did not start")
	}
	// The container changes while that check is stopped.
	f.native.State.Running, f.native.State.Status = false, container.StateExited
	m.IdentityChanged("task")
	_, running, err := ask(t, m)
	if err != nil || running {
		t.Fatal("a question after the event got the answer of the check before it", running, err)
	}
	if inspects.Load() != 2 {
		t.Fatalf("the question after the event did not ask the engine itself: %d inspections", inspects.Load())
	}
	close(release)
	<-first
	// The stopped check ended after the event: it must not have stored.
	if _, running, _ := ask(t, m); running {
		t.Fatal("a check that began before an event was kept")
	}
}

func TestNetworkIdentityNeverUsesTheCache(t *testing.T) {
	m, f, inspects := identityCacheFixture(t)
	_, _, _ = ask(t, m)
	first := inspects.Load()
	// An address release is proven from the engine's answer: ask it, whatever
	// the DNS cache holds.
	f.native.State.Running, f.native.State.Status = false, container.StateExited
	if _, running, err := m.NetworkIdentity(context.Background(), "task", 1); err != nil || running {
		t.Fatal("the proof read the cache", running, err)
	}
	if inspects.Load() == first {
		t.Fatal("NetworkIdentity did not ask the engine")
	}
}

func TestIdentityBoundCountsFromTheStartOfTheCheck(t *testing.T) {
	m, f, _ := identityCacheFixture(t)
	f.onInspect = func() error {
		time.Sleep(identityCacheTTL + 200*time.Millisecond)
		return nil
	}
	_, _, _ = ask(t, m)
	m.identities.mu.Lock()
	n := len(m.identities.items)
	m.identities.mu.Unlock()
	if n != 0 {
		t.Fatal("an answer already past the bound when its check ended was kept")
	}
	var calls int
	f.onInspect = func() error { calls++; return nil }
	_, _, _ = ask(t, m)
	if calls == 0 {
		t.Fatal("an answer older than the bound, counted from the end of its check, was used")
	}
}

func TestIdentityStoreDropsExpiredEntries(t *testing.T) {
	m, _, _ := identityCacheFixture(t)
	m.identities.mu.Lock()
	m.identities.items = map[string]identityEntry{"gone": {at: time.Now().Add(-time.Hour)}}
	m.identities.mu.Unlock()
	_, _, _ = ask(t, m)
	m.identities.mu.Lock()
	_, kept := m.identities.items["gone"]
	m.identities.mu.Unlock()
	if kept {
		t.Fatal("an expired entry kept its record")
	}
}

func TestIdentityOverlappingChecksLeaveNoFlight(t *testing.T) {
	m, f, inspects := identityCacheFixture(t)
	release := make(chan struct{})
	entered := make(chan struct{}, 2)
	f.onInspect = func() error {
		inspects.Add(1)
		entered <- struct{}{}
		if inspects.Load() == 1 {
			<-release
		}
		return nil
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _, _ = ask(t, m)
	}()
	<-entered
	m.IdentityChanged("task") // the second check starts after the first
	_, _, _ = ask(t, m)
	close(release)
	<-done
	if n := m.flightCount(); n != 0 {
		t.Fatalf("%d checks left in flight after both ended", n)
	}
}
