// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"strings"
	"testing"
)

func TestApplyIngressDeltaChangesOnlyTheRouteList(t *testing.T) {
	doc := []byte(`name: tool
services:
  web:
    image: example/web # pinned elsewhere
    x-sfc: {node: node-a}
x-sfc:
  logs: {keep: 7d}
  ingress:
    - {node: node-a, host: a.example, service: web, port: 8080}
    - id: api
      node: node-a
      host: api.example
      service: web
      port: 9090
    - {node: node-a, host: c.example, service: web, port: 8080}
`)
	out, err := ApplyIngressDelta(doc, IngressRouteDelta{
		Remove: []string{"route-1"},
		Update: []IngressRouteInput{{ID: "api", Node: "node-a", Host: "api.example", Prefix: "/v2", Service: "web", Port: 9091}},
		Add:    []IngressRouteInput{{ID: "docs", Node: "node-a", Host: "docs.example", Service: "web", Port: 8080, Health: "/readyz"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	c, err := ParseStandalone(out)
	if err != nil {
		t.Fatal(string(out), err)
	}
	routes := c.Sfc.Ingress.Routes
	if len(routes) != 3 || routes[0].ID != "api" || routes[0].Prefix != "/v2" || routes[0].Port != 9091 || routes[1].ID != "route-3" || routes[1].Host != "c.example" || routes[2].ID != "docs" || routes[2].HealthPath != "/readyz" {
		t.Fatal("routes", routes)
	}
	// The rest of the document is kept as written, comments included.
	if !strings.Contains(string(out), "# pinned elsewhere") || !strings.Contains(string(out), "keep: 7d") {
		t.Fatal(string(out))
	}
	// Removing every route drops the key; adding to a document without one
	// creates it.
	empty, err := ApplyIngressDelta(out, IngressRouteDelta{Remove: []string{"api", "route-3", "docs"}})
	if err != nil || strings.Contains(string(empty), "ingress") || !strings.Contains(string(empty), "logs") {
		t.Fatal(string(empty), err)
	}
	bare := []byte("services:\n  web: {image: example/web}\n")
	added, err := ApplyIngressDelta(bare, IngressRouteDelta{Add: []IngressRouteInput{{ID: "web", Node: "node-a", Host: "w.example", Service: "web", Port: 80}}})
	if err != nil {
		t.Fatal(err)
	}
	if c, err = ParseStandalone(added); err != nil || len(c.Sfc.Ingress.Routes) != 1 {
		t.Fatal(string(added), err)
	}
	for name, bad := range map[string]IngressRouteDelta{
		"empty":         {},
		"no add id":     {Add: []IngressRouteInput{{Host: "x.example"}}},
		"twice":         {Update: []IngressRouteInput{{ID: "api"}}, Remove: []string{"api"}},
		"unknown":       {Remove: []string{"missing"}},
		"exists":        {Add: []IngressRouteInput{{ID: "api", Node: "node-a", Host: "x.example"}}},
		"unknown patch": {Update: []IngressRouteInput{{ID: "missing", Node: "node-a", Host: "x.example"}}},
	} {
		if _, err := ApplyIngressDelta(doc, bad); err == nil {
			t.Fatal("accepted", name)
		}
	}
	for code, bad := range map[string]IngressRouteDelta{
		"INGRESS_ROUTE_UNKNOWN": {Remove: []string{"missing"}},
		"INGRESS_ROUTE_EXISTS":  {Add: []IngressRouteInput{{ID: "api", Node: "node-a", Host: "x.example"}}},
		"INVALID_INGRESS_DELTA": {},
	} {
		_, err := ApplyIngressDelta(doc, bad)
		if e, ok := err.(*InputError); !ok || e.Code != code {
			t.Fatal(code, err)
		}
	}
}

func TestOnlyIngressDiffersNamesAnyOtherChangedStep(t *testing.T) {
	f := makeFixture(t)
	build := func(host, image string) Blueprint {
		c := smallCompose(t)
		i := &IngressDeclaration{Node: "node-b", Host: host, Listeners: []ListenerDeclaration{{Address: "192.0.2.12:8080"}}, Runtime: DefaultIngressRuntime}
		i.Backend.Service, i.Backend.Port, i.Backend.HealthPath = "web", 8080, "/readyz"
		c.Sfc.Ingress = i
		if image != "" {
			web := c.Services["web"]
			web.Image = image
			c.Services["web"] = web
		}
		b, err := Compile(c, f.c, contextFor(t, f))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	base := build("app.test", "")
	if key, ok := OnlyIngressDiffers(base, build("other.test", "")); !ok {
		t.Fatal("ingress-only change", key)
	}
	changed := build("app.test", "docker.io/library/nginx@sha256:"+strings.Repeat("b", 64))
	if key, ok := OnlyIngressDiffers(base, changed); ok || !strings.Contains(key, "web") {
		t.Fatal("task change not named", key)
	}
}
