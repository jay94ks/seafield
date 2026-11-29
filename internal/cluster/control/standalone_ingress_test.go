// SPDX-License-Identifier: Apache-2.0

package control

import (
	"errors"
	"net/netip"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/ingress"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/deployment"
)

func TestStandaloneIngressDeltaPlansStoredDocumentWithoutRecreatingTask(t *testing.T) {
	f, task := ingressGatewayAcceptedWorkloadCore(t, true, "tcp")
	gateways := ingress.GatewayConfiguration{External: ingress.Gateway{Enabled: true, Addresses: []netip.Addr{netip.MustParseAddr("192.0.2.10")}, Ports: []uint16{9443}, Listeners: []ingress.Listener{{ID: "web", Address: "192.0.2.10:9443", TLS: true}}}}
	ingressGatewayOperationCore(t, f, "gateway", 0, gateways, f.node, state.Applied)
	apps, err := f.p.Apps(f.s)
	if err != nil {
		t.Fatal(err)
	}
	scope, _ := apps.StandaloneScope("tenant", "held")
	inventory, _ := apps.Inventory("tenant", scope)
	delta := &deployment.IngressRouteDelta{Add: []deployment.IngressRouteInput{{ID: "web", Node: "node-a", Host: "*", Service: "web", Port: 8080}}}
	request := AppPlanRequest{Standalone: &StandaloneDefinition{Name: "held", Lifetime: "temp"}, Ingress: delta, Expected: inventory.Revision()}
	raw, err := f.p.AppPlanArtifact(f.s, f.session, 10, "tenant", request)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := deployment.DecodeBlueprint(raw)
	if err != nil || plan.CheckStandaloneInput() != nil || plan.StandaloneName() != "held" || plan.Scope().App != scope || plan.Scope().Deployment != inventory.Scope().Deployment {
		t.Fatal("plan is not the stored standalone", err)
	}
	accepted, _ := inventory.Execution()
	if key, ok := deployment.OnlyIngressDiffers(accepted.Blueprint(), plan); !ok {
		t.Fatal("a step other than the ingress changed", key, task)
	}
	ingress := false
	for _, step := range plan.Steps() {
		ingress = ingress || step.Kind == "ingress"
	}
	if !ingress {
		t.Fatal("route not planned")
	}
	// The delta answers to the revision the caller saw, and owns no document.
	stale := request
	stale.Expected++
	if _, err := f.p.AppPlanArtifact(f.s, f.session, 10, "tenant", stale); !errors.Is(err, access.ErrConflict) {
		t.Fatal("stale revision", err)
	}
	withDocument := request
	withDocument.Document = []byte("services: {}\n")
	if _, err := f.p.AppPlanArtifact(f.s, f.session, 10, "tenant", withDocument); !errors.Is(err, ErrCatalog) {
		t.Fatal("document beside a delta", err)
	}
	missing := request
	missing.Standalone = &StandaloneDefinition{Name: "other"}
	if _, err := f.p.AppPlanArtifact(f.s, f.session, 10, "tenant", missing); !errors.Is(err, access.ErrDenied) {
		t.Fatal("unknown standalone", err)
	}
	unknown := request
	unknown.Ingress = &deployment.IngressRouteDelta{Remove: []string{"web"}}
	if _, err := f.p.AppPlanArtifact(f.s, f.session, 10, "tenant", unknown); inputCode(err) != "INGRESS_ROUTE_UNKNOWN" {
		t.Fatal("unknown route", err)
	}
}
