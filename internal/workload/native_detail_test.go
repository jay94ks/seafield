// SPDX-License-Identifier: Apache-2.0

package workload

import (
	"encoding/json"
	"net/netip"
	"strings"
	"testing"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	dockernet "github.com/moby/moby/api/types/network"
)

// A cluster app's container has no Task recipe: the projection shows its
// settings, environment names without values and mounts without host
// paths, and claims no drift.
func TestNativeDetailHidesValuesAndHostPaths(t *testing.T) {
	secret := "cluster-app-private-873"
	got := container.InspectResponse{ID: strings.Repeat("c", 64), Name: "/sfc-cluster-app-web", Image: "sha256:" + strings.Repeat("a", 64),
		Config:          &container.Config{Image: "sfc-web@sha256:" + strings.Repeat("b", 64), Entrypoint: []string{"/sfc-web"}, Cmd: []string{"serve"}, User: "10001:10001", Env: []string{"SFC_KEY=" + secret, "MODE=prod"}, Labels: map[string]string{"org.sfc.cluster-app": "web"}},
		HostConfig:      &container.HostConfig{ReadonlyRootfs: true, CapDrop: []string{"ALL"}},
		State:           &container.State{Running: true, Status: container.StateRunning},
		Mounts:          []container.MountPoint{{Type: mount.TypeBind, Source: "/var/lib/sfc/private-host-path", Destination: "/run/sfc", RW: false}},
		NetworkSettings: &container.NetworkSettings{Networks: map[string]*dockernet.EndpointSettings{"sfc-system": {NetworkID: "net-1", IPAddress: netip.MustParseAddr("10.254.0.2")}}},
	}
	d, err := NativeDetail(got)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(d)
	if strings.Contains(string(raw), secret) || strings.Contains(string(raw), "private-host-path") {
		t.Fatal("value or host path left the node", string(raw))
	}
	if len(d.Environment) != 2 || d.Environment[0].Name != "MODE" || d.Environment[1].Name != "SFC_KEY" || d.Environment[0].Value != nil || d.Environment[0].Drift {
		t.Fatalf("environment %+v", d.Environment)
	}
	if d.Name != "sfc-cluster-app-web" || d.Entrypoint[0] != "/sfc-web" || d.Command[0] != "serve" || d.User != "10001:10001" || !d.ReadOnlyRootFS || !d.Running {
		t.Fatalf("settings %+v", d)
	}
	if len(d.Mounts) != 1 || d.Mounts[0].Target != "/run/sfc" || !d.Mounts[0].ReadOnly || len(d.Networks) != 1 || d.Networks[0].IPv4 != "10.254.0.2" || d.Drift != nil {
		t.Fatalf("mounts/networks/drift %+v %+v %v", d.Mounts, d.Networks, d.Drift)
	}
}
