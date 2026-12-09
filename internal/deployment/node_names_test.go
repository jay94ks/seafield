// SPDX-License-Identifier: Apache-2.0

package deployment

import "testing"

// app.yaml names servers as people do; compile reads ids, and the parsed
// input stays as it was.
func TestResolveNodesGivesIDsAndKeepsTheInput(t *testing.T) {
	c := Compose{
		Services: map[string]ComposeService{"web": {Sfc: ServiceExtension{Node: "jay1", Nodes: []string{"jay1", "vps1", "0123456789abcdef"}}}},
		Volumes:  map[string]ComposeVolume{"data": {Sfc: VolumeExtension{Node: "jay1"}}},
		Sfc: AppExtension{
			Ingress:    &IngressDeclaration{Node: "vps1", Routes: []IngressRouteDeclaration{{Node: "vps1"}, {Node: "gone"}}},
			Registries: map[string]RegistryDeclaration{"main": {Node: "jay1"}},
		},
	}
	names := map[string]string{"jay1": "00000000000000a1", "vps1": "00000000000000b2"}
	r := c.resolveNodes(names)
	web := r.Services["web"].Sfc
	if web.Node != "00000000000000a1" || web.Nodes[1] != "00000000000000b2" || web.Nodes[2] != "0123456789abcdef" {
		t.Fatalf("service %+v", web)
	}
	if r.Volumes["data"].Sfc.Node != "00000000000000a1" || r.Sfc.Registries["main"].Node != "00000000000000a1" {
		t.Fatal("volume or registry", r.Volumes, r.Sfc.Registries)
	}
	if r.Sfc.Ingress.Node != "00000000000000b2" || r.Sfc.Ingress.Routes[0].Node != "00000000000000b2" || r.Sfc.Ingress.Routes[1].Node != "gone" {
		t.Fatalf("ingress %+v", r.Sfc.Ingress)
	}
	if c.Services["web"].Sfc.Node != "jay1" || c.Services["web"].Sfc.Nodes[0] != "jay1" || c.Sfc.Ingress.Node != "vps1" || c.Sfc.Ingress.Routes[0].Node != "vps1" || c.Volumes["data"].Sfc.Node != "jay1" {
		t.Fatal("input changed")
	}
}
