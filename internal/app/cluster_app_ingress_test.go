// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"net/netip"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/eventlog"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/storage"
)

type clusterAppIngressDeps struct {
	mu       sync.Mutex
	acquired []string
}

func (d *clusterAppIngressDeps) Acquire(_ context.Context, b ingress.BackendSpec, _ string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.acquired = append(d.acquired, b.Address.String())
	return nil
}
func (d *clusterAppIngressDeps) Release(context.Context, ingress.BackendSpec, string) error {
	return nil
}

// A cluster app's backend pool stands on every ingress server (the tree
// routes to it); the app's fixed address moving only updates the backend.
func TestClusterAppPoolFollowsTheApp(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	deps := &clusterAppIngressDeps{}
	m, err := ingress.Open(ctx, filepath.Join(t.TempDir(), "runtime.db"), deps)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	r := &Runtime{ingress: m, owner: "owner"}
	key := clusterAppIngressPrefix + "web"
	pass := func(backend *deployment.ClusterAppBackend, binding uint64) ingress.Observation {
		t.Helper()
		if err := r.reconcileClusterAppPool(ctx, "web", backend, binding); err != nil {
			t.Fatal(err)
		}
		o, err := m.Observe(key)
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	if o := pass(nil, 1); o.Generation != 1 || o.Draining || o.Gone || o.Error != "" {
		t.Fatalf("no endpoint yet: %+v", o)
	}
	if o := pass(&deployment.ClusterAppBackend{Node: "node-a", Address: netip.MustParseAddr("10.254.0.9")}, 2); o.Generation != 1 || o.Draining || !slices.Contains(deps.acquired, "10.254.0.9") {
		t.Fatalf("endpoint is a backend update, not a new generation: %+v %v", o, deps.acquired)
	}
	if o := pass(&deployment.ClusterAppBackend{Node: "node-b", Address: netip.MustParseAddr("10.254.0.9")}, 3); o.Generation != 1 || o.Draining || o.Revision != 3 {
		t.Fatalf("moved app: %+v", o)
	}
}

// On a cluster with no network yet the networks revision is 0. The pool of a
// cluster app must still stand (an empty one), pass after pass, with no
// failure to log, and take its backend when the app appears.
func TestClusterAppPoolBeforeAnyNetwork(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	deps := &clusterAppIngressDeps{}
	m, err := ingress.Open(ctx, filepath.Join(t.TempDir(), "runtime.db"), deps)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	r := &Runtime{ingress: m, owner: "owner"}
	for pass := 0; pass < 20; pass++ {
		if err := r.reconcileClusterAppPool(ctx, "web", nil, 0); err != nil {
			t.Fatal("pass", pass, "failed with the networks revision at 0:", err)
		}
	}
	o, err := m.Observe(clusterAppIngressPrefix + "web")
	if err != nil || o.Generation != 1 || o.Draining || o.Gone || o.Error != "" {
		t.Fatalf("the empty pool is not standing: %+v %v", o, err)
	}
	if err := r.reconcileClusterAppPool(ctx, "web", &deployment.ClusterAppBackend{Node: "node-a", Address: netip.MustParseAddr("10.254.0.9")}, 0); err != nil || !slices.Contains(deps.acquired, "10.254.0.9") {
		t.Fatal("the app appearing did not reach the pool", err, deps.acquired)
	}
}

// An observation from a cluster app route has no workspace: it is recorded as
// the server's own event instead of being refused for its tenant.
func TestClusterAppIngressEventsBelongToTheServer(t *testing.T) {
	self, err := identity.Ephemeral()
	if err != nil {
		t.Fatal(err)
	}
	defer clear(self.Private)
	db, err := storage.Open(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	store, err := eventlog.Open(db, [32]byte{92}, "node-a", self)
	if err != nil {
		t.Fatal(err)
	}
	r := &Runtime{events: store}
	now := uint64(time.Now().UnixMilli())
	r.ingressEvent(ingress.Event{Kind: "cert-expiring", Node: "node-a", Tenant: deployment.ClusterAppTenant, App: deployment.ClusterAppPrefix + "web", RouteID: "ui", Host: "sfc.example.com", Prefix: "/", Gateway: "local", ObservedAt: now})
	if r.moduleError != nil {
		t.Fatal(r.moduleError)
	}
	batch, err := store.Export(0, now+1)
	if err != nil || len(batch.Records) != 1 {
		t.Fatal(err, len(batch.Records))
	}
	if e := batch.Records[0].Event; e.Scope != "node" || e.Target.Tenant != "" || e.Target.App != "" || e.Target.Host != "sfc.example.com" {
		t.Fatalf("event: %+v", e)
	}
}

func TestClusterAppIngressKeysAreNotAppIngress(t *testing.T) {
	if !clusterAppIngressKey(clusterAppIngressPrefix+"web") || clusterAppIngressKey("tenant/shop/ingress/web") {
		t.Fatal("prefix")
	}
}
