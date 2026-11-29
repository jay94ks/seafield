// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"fmt"
	"net/netip"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/registry"
)

func TestRegistryIngressSpecServesTheAuthorityOverTLSToTheOwner(t *testing.T) {
	spec := registry.Specification{Tenant: "shop", ID: "images", Node: "node-a", Address: "0.0.0.0:5443", Authority: "Registry.Shop.Test", Blobs: registry.BlobLimits{BlobBytes: 4 << 30}}
	mapping := control.DefaultRegistryIngress(spec, "vps1", "external")
	entry := control.RegistryEntry{Spec: spec, Revision: 3, Ingress: &mapping, IngressRevision: 1}
	gateways := ingress.GatewayConfiguration{External: ingress.Gateway{Enabled: true, Listeners: []ingress.Listener{
		{ID: "plain", Address: "203.0.113.10:80"},
		{ID: "public-https", Address: "203.0.113.10:443", TLS: true},
		{ID: "other-https", Address: "203.0.113.10:8443", TLS: true},
	}}}
	limits := deployment.LowerIngressRuntime(deployment.DefaultIngressRuntime, 0, 0, 1<<20) // tenant buffer 1MiB: 16 requests
	backend := registryBackend{netip.MustParseAddr("10.254.240.3"), 5443, true}
	s, err := registryIngressSpec("node/vps1", entry, gateways, limits, backend)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Listeners) != 1 || s.Listeners[0].Shared != "public-https" {
		t.Fatalf("listeners %+v: only TLS on the authority's port", s.Listeners)
	}
	route := s.Routes[0]
	if route.Host != "registry.shop.test" || route.Prefix != "/" || route.Gateway != "external" || route.BlobLimits == nil || route.BlobLimits.TimeoutMS != 6*3600*1000 || route.BlobLimits.Requests != 16 || route.Limits.Requests != 16 {
		t.Fatalf("route %+v", route)
	}
	b := s.Services[0].Backends[0]
	if b.TLS == nil || b.TLS.ServerName != "registry.shop.test" || b.Address != backend.addr || b.Port != 5443 || b.HealthPath != registry.HealthPath || b.Node != "node-a" {
		t.Fatalf("backend %+v", b)
	}

	if _, err = registryIngressSpec("node/vps1", entry, gateways, limits, registryBackend{}); !errors.Is(err, errRegistryIngressUnreachable) {
		t.Fatal("unreachable owner accepted", err)
	}
	ported := entry
	ported.Spec.Authority = "registry.shop.test:5443"
	if _, err = registryIngressSpec("node/vps1", ported, gateways, limits, backend); !errors.Is(err, errRegistryIngressTLS) {
		t.Fatal("authority port with no gateway listener accepted", err)
	}
	local := mapping
	local.Gateway = "local"
	entry.Ingress = &local
	if _, err = registryIngressSpec("node/vps1", entry, gateways, limits, backend); !errors.Is(err, errRegistryIngressTLS) {
		t.Fatal("disabled local gateway accepted", err)
	}
}

func TestRegistryIngressProblemCodesAreTheOperatorFixableOnes(t *testing.T) {
	for err, want := range map[error]string{
		fmt.Errorf("wrapped: %w", errRegistryIngressUnreachable): control.RegistryIngressUnreachable,
		errRegistryIngressTLS: control.RegistryIngressTLSRequired,
	} {
		if code, known := registryIngressProblemCode(err); !known || code != want {
			t.Fatalf("%v -> %q %v", err, code, known)
		}
	}
	if _, known := registryIngressProblemCode(errors.New("json")); known {
		t.Fatal("an internal error was reported as a mapping problem")
	}
}
