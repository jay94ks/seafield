// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// Lines become one slot per address (two lines at one address are two
// entries); a declaration without routes is its host's root; a standalone
// targets itself, without a service.
func TestIngressAutoSlots(t *testing.T) {
	d := IngressDeclaration{Host: "shop.example.com", Routes: []IngressRouteDeclaration{
		{Host: "Shop.Example.com", Path: "/api/", Service: "api", Port: 8080},
		{Host: "shop.example.com", Path: "/api", Service: "api-next", Port: 8080},
		{Host: "shop.example.com", Path: "/api", Service: "api", Port: 8080},
		{Host: "shop.example.com", Service: "web", Port: 80},
	}}
	got, err := ingressAutoSlots("tenant", "shop", "", d, false)
	if err != nil || len(got) != 2 {
		t.Fatal(got, err)
	}
	if got[0].Address.String() != "shop.example.com" || got[1].Address.String() != "shop.example.com/api" || len(got[1].Entries) != 2 || got[1].Entries[0].Target.Service != "api" || got[1].Entries[0].ID != tree.EntryID(got[1].Entries[0].Target) {
		t.Fatal(got)
	}
	var plain IngressDeclaration
	plain.Host, plain.Backend.Service, plain.Backend.Port = "debug.example.com", "debug", 8080
	got, err = ingressAutoSlots("tenant", "progressive-x", "debug", plain, false)
	if err != nil || len(got) != 1 || got[0].Address.String() != "debug.example.com" {
		t.Fatal(got, err)
	}
	if e := got[0].Entries[0].Target; e.Kind != tree.TargetStandalone || e.Name != "debug" || e.Service != "" || e.Port != 8080 {
		t.Fatal(e)
	}
	if _, err := ingressAutoSlots("tenant", "shop", "", IngressDeclaration{Host: "bad host", Backend: plain.Backend}, false); err == nil {
		t.Fatal("bad host accepted")
	}
}

// Two x-sfc.ingress lines at one host/path are two backends of one slot,
// not a route conflict (X8 step 5).
func TestIngressTwoBackendsAtOneAddress(t *testing.T) {
	c := Compose{Services: map[string]ComposeService{"w2": {}, "w4": {}}}
	d := IngressDeclaration{Node: "n1", Runtime: DefaultIngressRuntime, Routes: []IngressRouteDeclaration{
		{Host: "app.example.com", Path: "/", Service: "w2", Port: 8080, HealthPath: "/", Gateway: "external"},
		{Host: "app.example.com", Path: "/", Service: "w4", Port: 8080, HealthPath: "/", Gateway: "external"},
	}}
	if err := validateIngressDeclaration(c, d); err != nil {
		t.Fatal(err)
	}
}

// Weights mode: weights on every line of a host/path make
// a weighted slot; mixed weights or a weight with a balance method are
// refused; without weights mode the weight is left out.
func TestIngressAutoSlotWeights(t *testing.T) {
	line := func(service string, weight uint32) IngressRouteDeclaration {
		return IngressRouteDeclaration{Host: "app.example.com", Service: service, Port: 8080, Weight: weight}
	}
	d := IngressDeclaration{Host: "app.example.com", Routes: []IngressRouteDeclaration{line("w2", 30), line("w4", 70)}}
	got, err := ingressAutoSlots("tenant", "app", "", d, true)
	if err != nil || len(got) != 1 || got[0].Rotation == nil || got[0].Rotation.Method != "weighted" || got[0].Entries[0].Weight+got[0].Entries[1].Weight != 100 {
		t.Fatal(got, err)
	}
	if got, _ = ingressAutoSlots("tenant", "app", "", d, false); got[0].Rotation != nil || got[0].Entries[0].Weight != 0 {
		t.Fatal("weights without v3", got)
	}
	refused := func(d IngressDeclaration, reason string) {
		t.Helper()
		_, err := ingressAutoSlots("tenant", "app", "", d, true)
		input, ok := err.(*InputError)
		if !ok || input.Code != "INVALID_INGRESS_ROUTE" || input.Path != "x-sfc.ingress "+reason {
			t.Fatal(reason, err)
		}
	}
	refused(IngressDeclaration{Host: "app.example.com", Routes: []IngressRouteDeclaration{line("w2", 30), line("w4", 0)}}, IngressWeightMixed)
	method := line("w2", 30)
	method.Balance = &ingress.Balance{Method: "least-request"}
	refused(IngressDeclaration{Host: "app.example.com", Routes: []IngressRouteDeclaration{method, line("w4", 70)}}, IngressWeightWithMethod)
}

// `weight: 0` is refused when the yaml is read (leave the key out for no
// weight); a weight written back keeps its value.
func TestIngressWeightZeroRefused(t *testing.T) {
	var d IngressDeclaration
	err := yaml.Unmarshal([]byte("- {host: app.example.com, service: w2, port: 8080, weight: 0}\n"), &d)
	if input, ok := err.(*InputError); !ok || input.Code != "INVALID_INGRESS_ROUTE" || input.Path != "x-sfc.ingress "+IngressWeightZero {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal([]byte("- {host: app.example.com, service: w2, port: 8080, weight: 30}\n"), &d); err != nil || d.Routes[0].Weight != 30 {
		t.Fatal(d, err)
	}
	out, err := yaml.Marshal(d)
	if err != nil || !strings.Contains(string(out), "weight: 30") {
		t.Fatal(string(out), err)
	}
	d.Routes[0].Weight = 0
	if out, _ = yaml.Marshal(d); strings.Contains(string(out), "weight") {
		t.Fatal(string(out))
	}
}
