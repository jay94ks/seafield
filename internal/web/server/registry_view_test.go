// SPDX-License-Identifier: Apache-2.0

package server

import (
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
)

// The card shows the node's reason only while it is about the current
// mapping: a report for an older mapping, or with no mapping left, is not
// shown.
func TestRegistryViewIngressProblemOnlyForTheCurrentMapping(t *testing.T) {
	in := &control.RegistryIngress{Node: "node-a", Gateway: "external"}
	problem := &control.RegistryIngressProblem{Node: "node-a", Code: control.RegistryIngressTLSRequired, IngressRevision: 3, At: 1_764_000_000}
	v := registryViewOf(control.RegistryView{Ingress: in, IngressRevision: 3, IngressProblem: problem})
	if p := v.IngressProblem; p == nil || p.Node != "node-a" || p.Code != control.RegistryIngressTLSRequired || p.At != "2025-11-24T16:00:00Z" {
		t.Fatalf("current = %+v", v.IngressProblem)
	}
	if v := registryViewOf(control.RegistryView{Ingress: in, IngressRevision: 4, IngressProblem: problem}); v.IngressProblem != nil {
		t.Fatalf("stale report shown: %+v", v.IngressProblem)
	}
	if v := registryViewOf(control.RegistryView{IngressRevision: 3, IngressProblem: problem}); v.IngressProblem != nil {
		t.Fatalf("report without mapping shown: %+v", v.IngressProblem)
	}
}
