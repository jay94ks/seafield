// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
)

// An ingress on the gateway of a node the tenant may not deploy on is
// refused with NODE_ADMISSION_REQUIRED naming the tenant's allowed nodes;
// with ingress-domain-permit the shared-listener ingress needs no grant on
// that node (the domain's owner or approval is its permit), while a node
// that does not take work still refuses.
func TestIngressOnSharedListenersNeedsNoNodeGrantWithDomainPermit(t *testing.T) {
	f := makeFixture(t)
	raw := strings.ReplaceAll(composeFixture, "DIGEST", strings.Repeat("a", 64))
	raw = strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(raw, "node: node-b", "node: node-a"), "10.240.20.10", "10.240.10.20"), "mysql-data", "mysql-local") + "x-sfc:\n  ingress:\n  - node: node-b\n    host: php-mysql.test\n    service: web\n    port: 8080\n    health: /readyz\n"
	c, e := ParseCompose([]byte(raw))
	if e != nil {
		t.Fatal(e)
	}
	tenant, _ := f.c.Tenant("tenant")
	cat, err := f.c.SetNodes("admin", "tenant", tenant.Revision, []string{"node-a"})
	if err != nil {
		t.Fatal(err)
	}
	for _, permit := range []bool{false, true} {
		ctx := contextFor(t, f)
		ctx.Features[FeatureIngressDomainPermit] = permit
		_, e := Compile(c, cat, ctx)
		if permit {
			if e != nil {
				t.Fatal("shared-listener ingress refused with the feature:", e)
			}
			// A node that does not take work refuses either way, naming that check.
			node := ctx.Nodes["node-b"]
			node.Draining = true
			ctx.Nodes["node-b"] = node
			if _, e = Compile(c, cat, ctx); e == nil || !strings.Contains(e.Error(), "does not take work") {
				t.Fatal("a draining gateway node was accepted:", e)
			}
			// The plan names its verdict and a gateway-only node's steps
			// take no node grant; the Task's node keeps it.
			ctx = contextFor(t, f)
			ctx.Features[FeatureIngressDomainPermit] = true
			plan, e := Compile(c, cat, ctx)
			if e != nil || !plan.DomainPermit() {
				t.Fatal("the plan does not carry the feature", e)
			}
			for _, step := range plan.Steps() {
				switch want := map[string]string{"node-a": "node-a", "node-b": ""}[step.Node]; {
				case step.Node == "node-b" && plan.StepNode(step) != "", step.Node == "node-a" && plan.StepNode(step) != want:
					t.Fatal("step node grant wrong:", step.Kind, step.Node, plan.StepNode(step))
				}
			}
			continue
		}
		if e == nil || !strings.HasPrefix(e.Error(), "NODE_ADMISSION_REQUIRED: node-b (the node does not take work now") {
			t.Fatal("without the feature the grant is required, with its committed text:", e)
		}
	}
}

// A Task on a node the tenant may not use is still refused with the feature
// on: only a node the app uses solely for shared-listener ingress is exempt.
func TestIngressDomainPermitKeepsGrantForTaskNodes(t *testing.T) {
	f := makeFixture(t)
	raw := strings.ReplaceAll(composeFixture, "DIGEST", strings.Repeat("a", 64)) + "x-sfc:\n  ingress:\n  - node: node-b\n    host: php-mysql.test\n    service: web\n    port: 8080\n    health: /readyz\n"
	c, e := ParseCompose([]byte(raw)) // mysql and its volume stay on node-b
	if e != nil {
		t.Fatal(e)
	}
	tenant, _ := f.c.Tenant("tenant")
	cat, err := f.c.SetNodes("admin", "tenant", tenant.Revision, []string{"node-a"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := contextFor(t, f)
	ctx.Features[FeatureIngressDomainPermit] = true
	if _, e := Compile(c, cat, ctx); e == nil || !strings.Contains(e.Error(), "NODE_ADMISSION_REQUIRED") {
		t.Fatal("a Task node without a grant was accepted with the feature:", e)
	}
}

func TestIngressDomainPermitIsNotBaseline(t *testing.T) {
	if buildinfo.Baseline(buildinfo.AppIngressDomainPermitV1) {
		t.Fatal("app-ingress-domain-permit is a verdict change and must not be baseline")
	}
}
