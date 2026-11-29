// SPDX-License-Identifier: Apache-2.0

package server

import "testing"

// A server with an external gateway but no app mapping still shows on the
// domain page's "인그레스 노드" card (GET /ingress) and as a linkable
// server (dns servers): sfcd's cluster-wide read lists only the servers of
// the selected mappings.
func TestIngressNodesWithoutMappings(t *testing.T) {
	f, fk := newFakeFixture(t)
	fk.DropIngressInstances("node-a")
	fakeLogin(t, f, "admin")
	_, all := f.do("GET", "/api/v1/ingress", nil)
	var nodeA map[string]any
	names := []string{}
	for _, n := range all["nodes"].([]any) {
		m := n.(map[string]any)
		names = append(names, m["node"].(string))
		if m["node"] == "node-a" {
			nodeA = m
		}
	}
	if len(names) != 3 || nodeA == nil || nodeA["external"] == nil || nodeA["module"] != "on" {
		t.Fatalf("nodes %v, node-a %v", names, nodeA)
	}
	// A tenant's view stays the servers of its own mappings.
	bobLogin(t, f)
	_, mine := f.do("GET", "/api/v1/ingress", nil)
	for _, n := range mine["nodes"].([]any) {
		if n.(map[string]any)["node"] == "node-a" {
			t.Fatalf("bob sees node-a: %v", mine)
		}
	}
}
