// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"strings"
	"testing"
)

// Compile errors are committed as the FSM's refusal reason, so their Code
// and Path text must not change between builds.
func TestAdmissionAndGatewayReasonsAreUnchanged(t *testing.T) {
	f := makeFixture(t)
	raw := strings.ReplaceAll(composeFixture, "DIGEST", strings.Repeat("a", 64))
	c, e := ParseCompose([]byte(raw))
	if e != nil {
		t.Fatal(e)
	}
	tenant, _ := f.c.Tenant("tenant")
	cat, err := f.c.SetNodes("admin", "tenant", tenant.Revision, []string{"node-a"})
	if err != nil {
		t.Fatal(err)
	}
	const want = "NODE_ADMISSION_REQUIRED: node-b (the node does not take work now; if its name was removed, deploy again after a node of that name joined again)"
	if _, e := Compile(c, cat, contextFor(t, f)); e == nil || e.Error() != want {
		t.Fatal("committed reason changed:", e)
	}
	if got := inputError("INGRESS_GATEWAY_REQUIRED", "node-b").Error(); got != "INGRESS_GATEWAY_REQUIRED: node-b" {
		t.Fatal("committed reason changed:", got)
	}
}
