// SPDX-License-Identifier: Apache-2.0

package workload

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"path/filepath"
	"testing"

	"github.com/jay94ks/seafield/internal/network"
	"github.com/jay94ks/seafield/internal/storage"
	"github.com/moby/moby/api/types/container"
	dockernet "github.com/moby/moby/api/types/network"
)

// A container is removed, and every network pin returned, after the engine
// refused to attach or detach an extra network.
func TestManagerRemovesAContainerAfterARefusedNetworkChange(t *testing.T) {
	for _, name := range []string{"attach", "detach", "second attach", "second detach", "unknown bridge", "unknown bridge, container gone"} {
		t.Run(name, func(t *testing.T) {
			f, b := twoNetworkFixture(t)
			single := makeStartFixture(t)
			b.leases["bridge-c"] = network.BridgeLease{Key: "bridge-c", NetworkID: "fixture-network-c", NetworkName: "fixture-bridge-c", Spec: network.BridgeSpec{Pools: []network.Pool{{Prefix: netip.MustParsePrefix("203.0.113.0/24"), Gateway: netip.MustParseAddr("203.0.113.1")}}}}
			f.native.Name, f.native.Config.Labels = single.native.Name, single.native.Config.Labels
			primary := f.native.NetworkSettings.Networks["fixture-bridge"]
			f.onStart = func() error {
				f.native.State = &container.State{Running: true, Status: container.StateRunning, StartedAt: "2026-11-28T07:00:00Z", Pid: 77}
				return nil
			}
			f.onStop = func(*http.Request) error {
				f.native.State = &container.State{Status: container.StateExited, StartedAt: "2026-11-28T07:00:00Z", FinishedAt: "2026-11-28T07:01:00Z"}
				return nil
			}
			names := map[string]string{"fixture-network-b": "fixture-bridge-b", "fixture-network-c": "fixture-bridge-c"}
			refused := errors.New("the engine refuses the network change")
			refuse, want := "", refused
			f.onConnect = func(id string, body []byte) error {
				if id == refuse {
					return refused
				}
				var q struct{ EndpointConfig *dockernet.EndpointSettings }
				if err := json.Unmarshal(body, &q); err != nil {
					return err
				}
				ip := q.EndpointConfig.IPAMConfig.IPv4Address
				f.native.NetworkSettings.Networks[names[id]] = &dockernet.EndpointSettings{NetworkID: id, IPAddress: ip, IPAMConfig: &dockernet.EndpointIPAMConfig{IPv4Address: ip}}
				return nil
			}
			f.onDisconnect = func(id string, _ []byte) error {
				if id == refuse {
					return refused
				}
				delete(f.native.NetworkSettings.Networks, names[id])
				return nil
			}
			one := f.spec
			two := one
			two.Attachments = append(append([]TaskAttachment(nil), one.Attachments...), TaskAttachment{Bridge: "bridge-c", BridgeGeneration: 1, IPv4: netip.MustParseAddr("203.0.113.7")})
			var from, to ContainerSpec
			switch name {
			case "unknown bridge", "unknown bridge, container gone":
				// This node has no record of the network to attach.
				from, to = single.spec, one
				b.unknown = map[string]bool{"bridge-b": true}
				refuse, want = "-", storage.ErrMissing
			case "attach":
				from, to, refuse = single.spec, one, "fixture-network-b"
			case "detach":
				from, to, refuse = one, single.spec, "fixture-network-b"
			case "second attach":
				from, to, refuse = single.spec, two, "fixture-network-c"
			case "second detach":
				from, to, refuse = two, single.spec, "fixture-network-c"
			}
			f.native.NetworkSettings.Networks = map[string]*dockernet.EndpointSettings{"fixture-bridge": primary}
			for _, a := range from.Attachments {
				n := b.leases[a.Bridge]
				f.native.NetworkSettings.Networks[n.NetworkName] = &dockernet.EndpointSettings{NetworkID: n.NetworkID, IPAddress: a.IPv4, IPAMConfig: &dockernet.EndpointIPAMConfig{IPv4Address: a.IPv4}}
			}
			m, err := OpenManager(filepath.Join(t.TempDir(), "workload.db"), f.engine, b)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = m.Close() }()
			ctx := context.Background()
			if err = m.Desired("task", 1, 1, &from, 4); err != nil {
				t.Fatal(err)
			}
			if err = m.Step(ctx, "task"); err != nil {
				t.Fatal("original start", err)
			}
			if err = m.Desired("task", 2, 1, &to, 4); err != nil {
				t.Fatal(err)
			}
			if err = m.Step(ctx, "task"); !errors.Is(err, want) {
				t.Fatal("the change was not refused:", err)
			}
			f.gone = name == "unknown bridge, container gone"
			if err = m.Desired("task", 3, 2, nil, 4); err != nil {
				t.Fatal(err)
			}
			for range 3 {
				if err = m.Step(ctx, "task"); err != nil {
					t.Log(err)
				}
				r, _ := m.View("task")
				if r.State.Pending == nil && !r.State.Applied.Present {
					for bridge, held := range b.pinned {
						if held {
							t.Error("pin kept after removal:", bridge)
						}
					}
					return
				}
				if f.removes > 0 {
					f.gone = true
				}
			}
			t.Fatal("not removed:", f.stops, f.removes, err)
		})
	}
}
