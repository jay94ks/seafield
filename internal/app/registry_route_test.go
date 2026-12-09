// SPDX-License-Identifier: Apache-2.0

package app

import (
	"net/netip"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/registry"
	"github.com/jay94ks/seafield/internal/registryroute"
	"github.com/jay94ks/seafield/internal/tenancy"
)

// The registry node's backend follows the serving run: loopback on the
// owner, the owner's server address elsewhere, and no target (at once)
// while it is stopped, starting with a problem, or unreachable.
func TestRegistryRouteBackendFollowsTheServingRun(t *testing.T) {
	spec := registry.Specification{Tenant: "shop", ID: "images", Node: "node-a", Address: "0.0.0.0:5443", Authority: "Registry.Shop.Test", Blobs: registry.BlobLimits{BlobBytes: 4 << 30}}
	nets := tenancy.Networks{}.WithServers(map[string]netip.Addr{"node-a": netip.MustParseAddr("10.254.240.3")})
	serving := control.RegistryEntry{Spec: spec, Active: &control.RegistryRun{Spec: spec, Ready: &control.RegistryObservation{At: 1}}}
	if b := registryRouteBackend(serving, "node-a", nets); b.Code != "" || b.Address != "127.0.0.1" || b.Port != 5443 || b.ServerName != "registry.shop.test" || b.BlobBytes != 4<<30 {
		t.Fatal("owner", b)
	}
	if b := registryRouteBackend(serving, "vps1", nets); b.Code != "" || b.Address != "10.254.240.3" {
		t.Fatal("remote", b)
	}
	lan := serving
	lanSpec := spec
	lanSpec.Address = "192.168.1.101:5443"
	lan.Active = &control.RegistryRun{Spec: lanSpec, Ready: &control.RegistryObservation{At: 1}}
	if b := registryRouteBackend(lan, "vps1", nets); b.Code != registryroute.CodeUnreachable {
		t.Fatal("LAN-only owner", b)
	}
	for name, e := range map[string]control.RegistryEntry{
		"stopped":  {Spec: spec},
		"starting": {Spec: spec, Active: &control.RegistryRun{Spec: spec}},
		"problem":  {Spec: spec, Active: &control.RegistryRun{Spec: spec, Ready: &control.RegistryObservation{At: 1}, StartProblem: &control.RegistryStartProblem{Code: control.RegistryDataForeign}}},
	} {
		if b := registryRouteBackend(e, "node-a", nets); b.Code != registryroute.CodeStopped {
			t.Fatal(name, b)
		}
	}
	if b := registryRouteBackend(control.RegistryEntry{Spec: spec, Deleted: true}, "node-a", nets); b.Code != registryroute.CodeUnknown {
		t.Fatal("deleted", b)
	}
}
