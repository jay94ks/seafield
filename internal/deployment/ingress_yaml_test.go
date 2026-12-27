// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"reflect"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/ingress"
	"gopkg.in/yaml.v3"
)

func TestIngressYAMLIsALineList(t *testing.T) {
	const list = `- {node: ` + srvB + `, host: Shop.Example.com, service: web, port: 8080, health: /readyz, aliases: [www]}
- {node: ` + srvB + `, host: shop.example.com, path: /admin/, ports: [8443], service: web, port: 8080, gateway: local, weight: 90, limits: {timeout: 5s, body: 1MiB}}
- {node: ` + srvB + `, host: shop.example.com, path: /admin, ports: [8443], service: web-next, port: 8080, gateway: local, weight: 10, limits: {timeout: 5s, body: 1MiB}}
`
	var d IngressDeclaration
	if err := yaml.Unmarshal([]byte(list), &d); err != nil {
		t.Fatal(err)
	}
	if d.Node != srvB || d.Runtime != DefaultIngressRuntime || len(d.Listeners) != 0 || len(d.Routes) != 3 {
		t.Fatalf("parse: %+v", d)
	}
	r := d.Routes[1]
	if r.Node != srvB || r.Weight != 90 || r.Gateway != "local" || r.Limits == nil || r.Limits.TimeoutMS != 5000 || r.Limits.BodyBytes != 1<<20 || r.Limits.IdleMS != DefaultRouteLimits.IdleMS || r.Limits.Requests != 64 {
		t.Fatalf("line 2: %+v %+v", r, r.Limits)
	}
	for i, want := range []string{"shop.example.com", "shop.example.com:8443/admin", "shop.example.com:8443/admin"} {
		a, err := d.Routes[i].Address()
		if err != nil || a.String() != want {
			t.Fatalf("address %d: %v %v", i, a, err)
		}
	}
	routes := IngressRoutes(d)
	if routes[0].ID != "route-1" || routes[0].Gateway != "external" || routes[0].HealthPath != "/readyz" || routes[1].ID != "route-2" || routes[1].HealthPath != "/" {
		t.Fatalf("routes: %+v", routes)
	}
	raw, err := yaml.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	var again IngressDeclaration
	if err := yaml.Unmarshal(raw, &again); err != nil || !reflect.DeepEqual(again.Routes, d.Routes) {
		t.Fatalf("round trip:\n%s%+v %v", raw, again, err)
	}
	if strings.Contains(string(raw), "id:") || strings.Contains(string(raw), "prefix") {
		t.Fatalf("old keys written:\n%s", raw)
	}
	// Lines may name different servers: each keeps its own.
	var mixed IngressDeclaration
	if err := yaml.Unmarshal([]byte(list+"- {node: "+srvA+", host: b.example.com, service: web, port: 8080}\n"), &mixed); err != nil || mixed.Routes[len(mixed.Routes)-1].Node != srvA || mixed.Node != mixed.Routes[0].Node || mixed.Node == srvA {
		t.Fatal("lines on two servers", mixed, err)
	}
	for name, bad := range map[string]struct{ doc, code string }{
		"object":     {"node: " + srvB + "\nhost: a.example.com\n", "INVALID_INGRESS"},
		"empty":      {"[]\n", "INVALID_INGRESS"},
		"both":       {strings.Replace(list, "gateway: local", "gateway: both", 1), "INVALID_INGRESS_ROUTE"},
		"id":         {strings.Replace(list, "health: /readyz", "health: /readyz, id: admin", 1), "INVALID_FIELD"},
		"prefix":     {strings.Replace(list, "path: /admin/", "prefix: /admin", 1), "INVALID_FIELD"},
		"secured":    {strings.Replace(list, "health: /readyz", "health: /readyz, secured: true", 1), "INVALID_FIELD"},
		"protocols":  {strings.Replace(list, "health: /readyz", "health: /readyz, protocols: [h2]", 1), "INVALID_FIELD"},
		"upgrade":    {strings.Replace(list, "health: /readyz", "health: /readyz, upgrade: true", 1), "INVALID_FIELD"},
		"kind":       {strings.Replace(list, "health: /readyz", "health: /readyz, kind: registry/forward", 1), "INVALID_FIELD"},
		"runtime":    {strings.Replace(list, "health: /readyz", "health: /readyz, runtime: {max_requests: 1}", 1), "INVALID_FIELD"},
		"listeners":  {strings.Replace(list, "health: /readyz", "health: /readyz, listeners: []", 1), "INVALID_FIELD"},
		"limit key":  {strings.Replace(list, "body: 1MiB}}", "body: 1MiB, connections: 3}}", 1), "INVALID_FIELD"},
		"limit time": {strings.Replace(list, "timeout: 5s, body: 1MiB}}", "timeout: soon, body: 1MiB}}", 1), "INVALID_FIELD"},
		"idle<resp":  {strings.Replace(list, "timeout: 5s, body: 1MiB}}", "idle: 2s, response: 3s}}", 1), "INVALID_FIELD"},
		"host":       {strings.Replace(list, "host: Shop.Example.com", "host: shop_example", 1), "INVALID_INGRESS_ROUTE"},
		"path":       {strings.Replace(list, "path: /admin/", "path: admin", 1), "INVALID_INGRESS_ROUTE"},
		"aliases":    {strings.Replace(list, "gateway: local, weight: 90", "gateway: local, weight: 90, aliases: [api]", 1), "INGRESS_HOST_CONFLICT"},
		"balance":    {strings.Replace(list, "weight: 10,", "weight: 10, balance: {method: weighted},", 1), "INVALID_INGRESS_ROUTE"},
		"limits":     {strings.Replace(list, "weight: 10, limits: {timeout: 5s", "weight: 10, limits: {timeout: 6s", 1), "INVALID_INGRESS_ROUTE"},
	} {
		var d IngressDeclaration
		if err := yaml.Unmarshal([]byte(bad.doc), &d); err == nil || !strings.Contains(err.Error(), bad.code) {
			t.Errorf("%s: %v, want %s", name, err, bad.code)
		}
	}
}

func TestIngressGatewayListenersAndLimits(t *testing.T) {
	d := IngressDeclaration{Node: srvB, Runtime: DefaultIngressRuntime, Routes: []IngressRouteDeclaration{{Host: "a.example.com", Service: "web", Port: 8080, Gateway: "external"}}}
	gateways := ingress.GatewayConfiguration{
		External: ingress.Gateway{Enabled: true, Listeners: []ingress.Listener{{ID: "http"}, {ID: "https", TLS: true}}},
		Local:    ingress.Gateway{Enabled: true, Listeners: []ingress.Listener{{ID: "internal"}}},
	}
	filled, err := GatewayListeners(d, gateways)
	if err != nil || len(filled.Listeners) != 2 || filled.Listeners[0].Shared != "http" || filled.Listeners[1].Shared != "https" {
		t.Fatalf("external: %+v %v", filled.Listeners, err)
	}
	d.Routes = append(d.Routes, IngressRouteDeclaration{Host: "a.internal", Service: "web", Port: 8080, Gateway: "local"})
	if filled, err = GatewayListeners(d, gateways); err != nil || len(filled.Listeners) != 3 {
		t.Fatalf("both gateways: %+v %v", filled.Listeners, err)
	}
	// A declaration naming its own listeners keeps them.
	own := d
	own.Listeners = []ListenerDeclaration{{Address: "192.0.2.1:80"}}
	if kept, err := GatewayListeners(own, ingress.GatewayConfiguration{}); err != nil || len(kept.Listeners) != 1 {
		t.Fatalf("own listeners: %+v %v", kept.Listeners, err)
	}
	gateways.Local.Enabled = false
	if _, err := GatewayListeners(d, gateways); err == nil || !strings.Contains(err.Error(), "INGRESS_GATEWAY_REQUIRED") {
		t.Fatalf("disabled gateway: %v", err)
	}
	r := LowerIngressRuntime(DefaultIngressRuntime, 0, 128, 1<<20)
	if r.MaxConnections != 128 || r.BufferBytes != 1<<20 || r.MaxRequests != 16 || r.validate() != nil {
		t.Fatalf("lowered: %+v", r)
	}
	if r := LowerIngressRuntime(DefaultIngressRuntime, 0, 0, 0); r != DefaultIngressRuntime || r.validate() != nil {
		t.Fatalf("default: %+v", r)
	}
}
