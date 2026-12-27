// SPDX-License-Identifier: Apache-2.0

package network

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/reconcile"
	"github.com/jay94ks/seafield/internal/schema"
	dockernet "github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
)

// The one network the old cluster made for a Bridge is taken over under its
// old name; anything else about it is refused and no network is made beside
// it.
func TestOldNetworkIsTakenOver(t *testing.T) {
	ctx := context.Background()
	engineAPI := &networkList{byID: map[string]dockernet.Inspect{}}
	server := httptest.NewServer(engineAPI)
	defer server.Close()
	api, err := client.New(client.WithHost("tcp://"+server.Listener.Addr().String()), client.WithAPIVersion("1.51"))
	if err != nil {
		t.Fatal(err)
	}
	mine := &engine.Client{API: api, Owner: "new-owner"}
	const key, oldKey = "network/bridge/shop/web/lan/new-node", "network/bridge/shop/web/lan/old-node"
	spec := BridgeSpec{Schema: 1, Network: "lan", Owner: "new-owner", MTU: 1400, Lifecycle: schema.Lifecycle{}, Pools: []Pool{{ID: "pool", Network: "lan", Owner: "new-owner", MTU: 1400}}}
	if err := json.Unmarshal([]byte(`{"Prefix":"10.91.0.0/24","Gateway":"10.91.0.1"}`), &spec.Pools[0]); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(spec)
	op := reconcile.Operation{ID: 1, Kind: reconcile.Apply, Target: reconcile.Resource{Present: true, Generation: 3, Spec: string(raw)}}
	create := func(owner, name string, s BridgeSpec) string {
		t.Helper()
		id := engine.Identity{Name: name, Labels: map[string]string{"org.sfc.owner": owner, "org.sfc.kind": "bridge", "org.sfc.key": oldKey, "org.sfc.generation": "7"}}
		return engineAPI.add(name, id.Labels, s)
	}
	open := true
	path := filepath.Join(t.TempDir(), "old.json")
	driver := func() *BridgeDriver {
		t.Helper()
		old, err := OpenOldNetworks(path, func(context.Context, string) (OldSource, bool, error) {
			return OldSource{Key: oldKey, Owners: []string{"old-owner"}}, true, nil
		}, func() bool { return open })
		if err != nil {
			t.Fatal(err)
		}
		return &BridgeDriver{Engine: mine, Old: old}
	}
	refused := func(why string) {
		t.Helper()
		_, err := driver().Execute(ctx, key, op)
		if err == nil || !strings.Contains(err.Error(), why) {
			t.Fatalf("want a refusal naming %q, got %v", why, err)
		}
		if n := len(engineAPI.byID); n == 0 {
			t.Fatal("no network left")
		}
	}

	other := spec
	other.Internal = true
	id := create("old-owner", "sfc-bridge-aaaaaaaaaaaaaaaaaaaaaaaa", other)
	refused("internal=true")
	engineAPI.drop(id)

	first := create("old-owner", "sfc-bridge-bbbbbbbbbbbbbbbbbbbbbbbb", spec)
	second := create("old-owner", "sfc-bridge-cccccccccccccccccccccccc", spec)
	refused("2 networks")
	engineAPI.drop(second)

	got, err := driver().Inspect(ctx, key, op)
	if err != nil || got != reconcile.EffectApplied {
		t.Fatal("take over", got, err)
	}
	device, err := BridgeDeviceName("new-owner", key, 3, sha256.Sum256(raw))
	computed, err2 := mine.Identity("bridge", key, op.Target)
	if err != nil || err2 != nil || device != bridgeDeviceName(computed) {
		t.Fatal("the committed device name depends on the record", device, err, err2)
	}
	if local := LocalDevice(device); local != "mdbbbbbbbbbbbb" {
		t.Fatal("local device", local)
	}
	// A restart reads the record; applying makes nothing.
	if got, err = driver().Execute(ctx, key, op); err != nil || got != reconcile.EffectApplied || len(engineAPI.byID) != 1 {
		t.Fatal("apply after restart", got, err, engineAPI.byID)
	}
	remove := reconcile.Operation{ID: 2, Kind: reconcile.Remove, Target: op.Target}
	if _, err = driver().Execute(ctx, key, remove); err == nil {
		t.Fatal("removed while the cutover is open")
	}
	engineAPI.drop(first)
	if _, err = driver().Execute(ctx, key, op); err == nil || !strings.Contains(err.Error(), "is gone") || len(engineAPI.byID) != 0 {
		t.Fatal("a recorded network that is gone", err)
	}
}

// A network that may be the old one stops the Bridge while the cutover is
// open. After it closes, a changed Bridge replaces a taken-over network.
func TestOldNetworkSuspectsAndChanges(t *testing.T) {
	ctx := context.Background()
	engineAPI := &networkList{byID: map[string]dockernet.Inspect{}}
	server := httptest.NewServer(engineAPI)
	defer server.Close()
	api, err := client.New(client.WithHost("tcp://"+server.Listener.Addr().String()), client.WithAPIVersion("1.51"))
	if err != nil {
		t.Fatal(err)
	}
	mine := &engine.Client{API: api, Owner: "new-owner"}
	const key, oldKey = "network/bridge/shop/web/lan/new-node", "network/bridge/shop/web/lan/old-node"
	spec := BridgeSpec{Schema: 1, Network: "lan", Owner: "new-owner", MTU: 1400, Lifecycle: schema.Lifecycle{}, Pools: []Pool{{ID: "pool", Network: "lan", Owner: "new-owner", MTU: 1400}}}
	if err := json.Unmarshal([]byte(`{"Prefix":"10.92.0.0/24","Gateway":"10.92.0.1"}`), &spec.Pools[0]); err != nil {
		t.Fatal(err)
	}
	operation := func(s BridgeSpec) reconcile.Operation {
		raw, _ := json.Marshal(s)
		return reconcile.Operation{ID: 1, Kind: reconcile.Apply, Target: reconcile.Resource{Present: true, Generation: 3, Spec: string(raw)}}
	}
	open := true
	path := filepath.Join(t.TempDir(), "old.json")
	protected := errors.New("protection is missing")
	driver := func() *BridgeDriver {
		t.Helper()
		old, err := OpenOldNetworks(path, func(context.Context, string) (OldSource, bool, error) {
			return OldSource{Key: oldKey, Owners: []string{"old-owner"}}, true, nil
		}, func() bool { return open })
		if err != nil {
			t.Fatal(err)
		}
		old.mtu = func(string) (int, bool) { return 1400, true }
		return &BridgeDriver{Engine: mine, Old: old, Protect: func(context.Context, string, reconcile.Resource) error { return protected }}
	}
	labels := func(owner, key string) map[string]string {
		return map[string]string{"org.sfc.owner": owner, "org.sfc.kind": "bridge", "org.sfc.key": key}
	}
	for name, l := range map[string]map[string]string{
		"unknown owner": labels("someone", oldKey),
		"its addresses": labels("old-owner", "network/bridge/shop/web/lan/other-node"),
	} {
		id := engineAPI.add("sfc-bridge-dddddddddddddddddddddddd", l, spec)
		if err := driver().takeOver(ctx, key, operation(spec)); err == nil || !strings.Contains(err.Error(), name) || !strings.Contains(err.Error(), "sfc-bridge-dddd") {
			t.Fatal(name, err)
		}
		engineAPI.drop(id)
	}
	if err := driver().takeOver(ctx, key, operation(spec)); err != nil {
		t.Fatal("no old network here", err)
	}

	wider := spec
	wider.MTU = 1500
	wider.Pools = []Pool{spec.Pools[0]}
	wider.Pools[0].MTU = 1500
	engineAPI.add("sfc-bridge-eeeeeeeeeeeeeeeeeeeeeeee", labels("old-owner", oldKey), spec)
	if err := driver().takeOver(ctx, key, operation(wider)); err == nil || !strings.Contains(err.Error(), "MTU 1400") {
		t.Fatal("another MTU is taken over", err)
	}

	// A managed gateway is not applied before it is protected.
	managed := spec
	managed.GatewayMode = ManagedGatewayMode
	other := engineAPI.byID["eeeeeeeeeeeeeeeeeeeeeeee"]
	other.Options = map[string]string{"com.docker.network.bridge.gateway_mode_ipv4": ManagedGatewayMode}
	engineAPI.byID["eeeeeeeeeeeeeeeeeeeeeeee"] = other
	if got, err := driver().Inspect(ctx, key, operation(managed)); !errors.Is(err, protected) || got == reconcile.EffectApplied {
		t.Fatal("applied without protection", got, err)
	}
	protected = nil
	if got, err := driver().Inspect(ctx, key, operation(managed)); err != nil || got != reconcile.EffectApplied {
		t.Fatal("protected", got, err)
	}

	changed := managed
	changed.MTU, changed.Pools = 1500, wider.Pools
	if _, err := driver().Execute(ctx, key, operation(changed)); err == nil || !strings.Contains(err.Error(), "cutover is open") {
		t.Fatal("replaced while the cutover is open", err)
	}
	if _, err := driver().Inspect(ctx, key, operation(changed)); err == nil || !strings.Contains(err.Error(), "removed and made again") {
		t.Fatal("a changed MTU counts as applied", err)
	}
	open = false
	// The fake refuses the create: what matters is that the old network went.
	_, _ = driver().Execute(ctx, key, operation(changed))
	if len(engineAPI.byID) != 0 || len(driver().Old.Keys()) != 0 {
		t.Fatal("the old network is not replaced", engineAPI.byID)
	}
}

// networkList is the part of the Engine API the takeover reads.
type networkList struct{ byID map[string]dockernet.Inspect }

func (l *networkList) add(name string, labels map[string]string, s BridgeSpec) string {
	id := name[len(name)-24:]
	n := dockernet.Inspect{Network: dockernet.Network{Name: name, ID: id, Driver: EngineDriver, Scope: "local", EnableIPv4: true, Internal: s.Internal, Labels: labels, IPAM: dockernet.IPAM{Driver: "default", Config: []dockernet.IPAMConfig{{Subnet: s.Pools[0].Prefix, Gateway: s.Pools[0].Gateway}}}}}
	l.byID[id] = n
	return id
}

func (l *networkList) drop(id string) { delete(l.byID, id) }

func (l *networkList) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	if r.Method == http.MethodDelete {
		for id, n := range l.byID {
			if n.ID == name || n.Name == name {
				delete(l.byID, id)
			}
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusInternalServerError) // nothing may be made
		return
	}
	if name == "networks" {
		out := []dockernet.Summary{}
		for _, n := range l.byID {
			out = append(out, dockernet.Summary{Network: n.Network})
		}
		_ = json.NewEncoder(w).Encode(out)
		return
	}
	for _, n := range l.byID {
		if n.Name == name || n.ID == name {
			_ = json.NewEncoder(w).Encode(n)
			return
		}
	}
	w.WriteHeader(http.StatusNotFound)
	_, _ = w.Write([]byte(`{"message":"no such network"}`))
}
