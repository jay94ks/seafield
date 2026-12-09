// SPDX-License-Identifier: Apache-2.0

package clusterapp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"

	"github.com/moby/moby/client"

	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/reconcile"
)

// refusingBridges refuses every lease, as a Bridge whose member drains does.
type refusingBridges struct {
	mu       sync.Mutex
	returned []string
}

func (b *refusingBridges) Acquire(context.Context, string, string, uint64) (network.BridgeLease, error) {
	return network.BridgeLease{}, reconcile.ErrLease
}
func (b *refusingBridges) InspectConsumer(context.Context, string, string, uint64) (network.BridgeLease, error) {
	return network.BridgeLease{}, reconcile.ErrLease
}
func (b *refusingBridges) ReturnConsumer(_, consumer string, _ uint64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.returned = append(b.returned, consumer)
	return nil
}

// A cluster app container that is gone while its Bridge refuses the lease
// (the lab after node rotate-key: the system network member drains) ends
// not applied on Recover, so the next Desired runs, instead of staying
// recovery-required. Nothing reached the Engine's create.
func TestRecoverWithoutContainerAndRefusedLeaseIsNotApplied(t *testing.T) {
	var creates int
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/containers/create") {
			mu.Lock()
			creates++
			mu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]string{"message": "No such container"})
	}))
	defer srv.Close()
	api, err := client.New(client.WithHost("tcp://"+strings.TrimPrefix(srv.URL, "http://")), client.WithVersion("1.47"))
	if err != nil {
		t.Fatal(err)
	}
	defer api.Close()
	bridges := &refusingBridges{}
	d := &driver{engine: &engine.Client{API: api, Owner: "node-a"}, bridges: bridges}
	spec := ContainerSpec{Schema: 1, App: Web, Image: "sha256:aa", Digest: "sha256:bb", Bridge: "bridge/sys", BridgeGeneration: 1, Address: netip.MustParseAddr("10.254.7.2"), User: "10001", Cmd: []string{"/web"}}
	raw, _ := json.Marshal(spec)
	op := reconcile.Operation{Kind: reconcile.Apply, Target: reconcile.Resource{Present: true, Generation: 1, Spec: string(raw)}}
	outcome, err := d.Recover(context.Background(), journalKey(Web), op)
	if outcome != reconcile.EffectNotApplied || !errors.Is(err, errNotCreated) || !errors.Is(err, reconcile.ErrLease) {
		t.Fatalf("recover: %v %v", outcome, err)
	}
	if creates != 0 || len(bridges.returned) != 1 || !strings.HasPrefix(bridges.returned[0], "cluster-app/"+Web+"/") {
		t.Fatalf("creates %d returned %v", creates, bridges.returned)
	}
}

// A pending Apply whose spec the Engine refuses (lab after #1453: the old
// spec binds a run dir under native-owners that no longer exists) ends not
// applied on Recover, so the next Desired with the right path runs, instead
// of staying recovery-required.
func TestRecoverWithEngineRefusedCreateIsNotApplied(t *testing.T) {
	var creates int
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/containers/create") {
			mu.Lock()
			creates++
			mu.Unlock()
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "invalid mount config for type \"bind\": bind source path does not exist: /var/lib/sfc/native-owners/x/cluster-apps/web/run"})
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]string{"message": "No such container"})
	}))
	defer srv.Close()
	api, err := client.New(client.WithHost("tcp://"+strings.TrimPrefix(srv.URL, "http://")), client.WithVersion("1.47"))
	if err != nil {
		t.Fatal(err)
	}
	defer api.Close()
	bridges := &leasingBridges{}
	d := &driver{engine: &engine.Client{API: api, Owner: "node-a"}, bridges: bridges}
	spec := ContainerSpec{Schema: 1, App: Web, Image: "sha256:aa", Digest: "sha256:bb", Bridge: "bridge/sys", BridgeGeneration: 1, Address: netip.MustParseAddr("10.254.7.2"), User: "10001", Cmd: []string{"/web"}, Binds: []Bind{{Source: "/var/lib/sfc/native-owners/x/cluster-apps/web/run", Target: ContainerRunDir}}}
	raw, _ := json.Marshal(spec)
	op := reconcile.Operation{Kind: reconcile.Apply, Target: reconcile.Resource{Present: true, Generation: 2, Spec: string(raw)}}
	outcome, err := d.Recover(context.Background(), journalKey(Web), op)
	if outcome != reconcile.EffectNotApplied || !errors.Is(err, errNotCreated) {
		t.Fatalf("recover: %v %v", outcome, err)
	}
	if creates != 1 || len(bridges.returned) != 1 {
		t.Fatalf("creates %d returned %v", creates, bridges.returned)
	}
}

// leasingBridges grants every lease.
type leasingBridges struct {
	refusingBridges
}

func (b *leasingBridges) Acquire(context.Context, string, string, uint64) (network.BridgeLease, error) {
	return network.BridgeLease{NetworkID: "net-sys"}, nil
}
