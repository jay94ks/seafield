// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"net/netip"
	"testing"
)

func TestClusterAppIngressSpecRoutesToTheEndpoint(t *testing.T) {
	d := IngressDeclaration{Runtime: DefaultIngressRuntime, Listeners: []ListenerDeclaration{{Shared: "internal-https"}}}
	addr := netip.MustParseAddr("10.254.0.2")
	s, err := ClusterAppIngressSpec("owner", "web", d, &ClusterAppBackend{Node: "node-b", Address: addr}, 7)
	if err != nil {
		t.Fatal(err)
	}
	b := s.Services[0].Backends[0]
	if s.Tenant != ClusterAppTenant || s.App != "cluster-app/web" || !s.DynamicBackends || s.BindingRevision != 7 || b.Address != addr || b.Port != 8080 || b.HealthPath != "/healthz" || b.Network != "sfc-system" || b.Node != "node-b" {
		t.Fatalf("spec: %+v", s)
	}
	// no endpoint yet: no backend, the listeners still stand
	if s, err = ClusterAppIngressSpec("owner", "web", d, nil, 7); err != nil || len(s.Services[0].Backends) != 0 {
		t.Fatalf("no endpoint: %+v %v", s, err)
	}
}
