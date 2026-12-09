// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// gatedDependencies refuses the backends in refuse, like a backend whose
// server path is not open yet.
type gatedDependencies struct {
	mu     sync.Mutex
	refuse map[string]bool
}

func (d *gatedDependencies) Acquire(_ context.Context, b BackendSpec, _ string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.refuse[b.ID] {
		return ErrRoute
	}
	return nil
}
func (d *gatedDependencies) Release(context.Context, BackendSpec, string) error { return nil }

// lab 2026-12-06 (root-fix problem 2): one backend whose path is not open
// after a restart kept the whole instance from starting. The instance
// starts with the backend it could acquire; the other is held unhealthy,
// though its check passes, until it is acquired.
func TestOneUnacquiredBackendDoesNotHoldTheOthers(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") }))
	defer up.Close()
	deps := &gatedDependencies{refuse: map[string]bool{"b2": true}}
	m, err := Open(ctx, filepath.Join(t.TempDir(), "ingress.db"), deps)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	s := sharedTestSpec("team", "app", "a.test", up.URL)
	b2 := s.Services[0].Backends[0]
	b2.ID, b2.Task, b2.Node = "b2", "task/b2", "node-b"
	s.Services[0].Backends[0].ID = "b1"
	s.Services[0].Backends = append(s.Services[0].Backends, b2)
	if err = m.Reconcile(ctx, "app", 1, 1, &s); !errors.Is(err, ErrBackendsPending) {
		t.Fatal("the refused backend was not reported as pending", err)
	}
	healthy := func() map[string]bool {
		i := m.instances["app"]
		i.mu.Lock()
		defer i.mu.Unlock()
		out := map[string]bool{}
		for _, b := range i.record.Balances["web"].Backends {
			out[b.Spec.ID] = b.Spec.Healthy
		}
		if !i.started {
			t.Fatal("instance did not start with one backend acquired")
		}
		return out
	}
	until := func(want map[string]bool) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for {
			got := healthy()
			if got["b1"] == want["b1"] && got["b2"] == want["b2"] {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal("backends", got, "want", want)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	until(map[string]bool{"b1": true, "b2": false})
	// Its checks pass meanwhile; it still waits for the acquisition.
	time.Sleep(300 * time.Millisecond)
	if healthy()["b2"] {
		t.Fatal("unacquired backend served")
	}
	deps.mu.Lock()
	deps.refuse = nil
	deps.mu.Unlock()
	if err = m.Reconcile(ctx, "app", 1, 1, &s); err != nil {
		t.Fatal(err)
	}
	until(map[string]bool{"b1": true, "b2": true})
	// Acquired once, a later failed recheck keeps it serving (its borrow
	// is still held).
	deps.mu.Lock()
	deps.refuse = map[string]bool{"b2": true}
	deps.mu.Unlock()
	if err = m.Reconcile(ctx, "app", 1, 1, &s); err == nil {
		t.Fatal("the refused backend was not reported")
	}
	time.Sleep(200 * time.Millisecond)
	if !healthy()["b2"] {
		t.Fatal("acquired backend dropped on a failed recheck")
	}
}
