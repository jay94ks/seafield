// SPDX-License-Identifier: Apache-2.0

package ingress

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

// An instance that retired (drained to Gone) is freed: the manager keeps its
// floor and answers Observe as Gone, but holds no record of it, and a later
// Reconcile of the key starts a fresh instance that inherits none of it.
func TestRetiredInstancesAreFreedAndStartFreshOnRedeploy(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") }))
	defer backend.Close()
	path := filepath.Join(t.TempDir(), "ingress.db")
	m, err := Open(ctx, path, boundaryDependencies{})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	const apps = 40
	for n := 0; n < apps; n++ {
		key := fmt.Sprintf("app-%d", n)
		s := sharedTestSpec("team", key, key+".test", backend.URL)
		if err = m.Reconcile(ctx, key, 1, 1, &s); err != nil {
			t.Fatal(err)
		}
	}
	if m.Held() != apps {
		t.Fatalf("held %d", m.Held())
	}
	// delete every app but the last five: drain, then Gone
	live := 5
	for n := 0; n < apps-live; n++ {
		key := fmt.Sprintf("app-%d", n)
		kept, _ := m.Kept(key)
		kept.Lifecycle.Drain, kept.Lifecycle.Nonce = true, [16]byte{1}
		deadline := time.Now().Add(5 * time.Second)
		for {
			_ = m.Reconcile(ctx, key, 2, 1, &kept)
			if o, err := m.Observe(key); err == nil && o.Gone {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s never retired", key)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	if m.Held() != live || len(m.RetiredKeys()) != apps-live {
		t.Fatalf("held %d retired %d, want %d and %d", m.Held(), len(m.RetiredKeys()), live, apps-live)
	}
	if o, err := m.Observe("app-0"); err != nil || !o.Gone || o.Generation != 1 || o.Revision != 2 {
		t.Fatalf("retired observe: %+v %v", o, err)
	}
	// asked to drain again, or deleted: nothing to do, no error
	kept := sharedTestSpec("team", "app-0", "app-0.test", backend.URL)
	kept.Lifecycle.Drain, kept.Lifecycle.Nonce = true, [16]byte{1}
	if err = m.Reconcile(ctx, "app-0", 2, 1, &kept); err != nil {
		t.Fatalf("drain of a retired instance: %v", err)
	}
	if err = m.Reconcile(ctx, "app-0", 2, 1, nil); err != nil {
		t.Fatalf("delete of a retired instance: %v", err)
	}
	// the retired generation cannot serve again; an older one is refused
	s := sharedTestSpec("team", "app-0", "app-0.test", backend.URL)
	if err = m.Reconcile(ctx, "app-0", 3, 1, &s); err == nil {
		t.Fatal("a retired generation served again")
	}
	if err = m.Reconcile(ctx, "app-0", 3, 2, &s); err != nil {
		t.Fatalf("redeploy: %v", err)
	}
	if o, err := m.Observe("app-0"); err != nil || o.Gone || o.Generation != 2 || m.Held() != live+1 || len(m.RetiredKeys()) != apps-live-1 {
		t.Fatalf("redeployed: %+v %v held=%d", o, err, m.Held())
	}
	// a restart keeps the retired ones out of memory
	m.Close()
	m2, err := Open(ctx, path, boundaryDependencies{})
	if err != nil {
		t.Fatal(err)
	}
	defer m2.Close()
	if m2.Held() != live+1 {
		t.Fatalf("after reopen held %d, want %d", m2.Held(), live+1)
	}
	// the goals are gone: forget the retired keys, memory and disk
	var keys []string
	for n := 1; n < apps-live; n++ {
		keys = append(keys, fmt.Sprintf("app-%d", n))
	}
	keys = append(keys, "app-39") // held, not retired: untouched
	if err = m2.Forget(keys); err != nil {
		t.Fatal(err)
	}
	if got := len(m2.RetiredKeys()); got != 0 {
		t.Fatalf("after forget retired %d, want 0", got)
	}
	if m2.Held() != live+1 {
		t.Fatalf("forget touched a held instance: %d", m2.Held())
	}
	m2.Close()
	m3, err := Open(ctx, path, boundaryDependencies{})
	if err != nil {
		t.Fatal(err)
	}
	defer m3.Close()
	if got := m3.RetiredKeys(); len(got) != 0 {
		t.Fatalf("after reopen retired %v", got)
	}
}
