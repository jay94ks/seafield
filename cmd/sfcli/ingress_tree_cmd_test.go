// SPDX-License-Identifier: Apache-2.0

package main

import (
	"reflect"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/ingress/tree"
)

func TestIngressTreeAndSlotCommands(t *testing.T) {
	f := newCLIFixture(t)
	var empty struct {
		Scope string
		Slots map[string]tree.Slot
	}
	f.json(&empty, "ingress", "tree", "--cluster")
	if empty.Scope != "-" || len(empty.Slots) != 0 {
		t.Fatalf("%+v", empty)
	}
	// No domain covers the host: the plan's code is shown, nothing is sent.
	if _, diag := f.runBoth(1, "ingress", "slot", "add", "web.example.com", "--cluster", "--target", "cluster-app/web"); !strings.Contains(diag, "INGRESS_DOMAIN_UNKNOWN") || !strings.Contains(diag, "sfcli ingress domain add") {
		t.Fatal(diag)
	}
	// The domain command writes the tree's domain point.
	f.run(0, "ingress", "domain", "add", "other.test", "--owner", "shop")
	f.run(1, "ingress", "domain", "add", "other.test")
	f.run(2, "--tenant", "shop", "ingress", "domain", "add", "x.test")
	var domains struct{ Points map[string]tree.Point }
	f.json(&domains, "ingress", "tree", "--cluster")
	if pt, ok := domains.Points[tree.PointID(tree.PointHost, tree.Address{Host: "other.test"})]; !ok || !pt.Domain || pt.Owner != (tree.Owner{Kind: tree.OwnerTenant, Tenant: "shop"}) {
		t.Fatalf("tenant domain %+v", domains.Points)
	}
	f.run(0, "ingress", "domain", "remove", "other.test")
	f.run(0, "ingress", "domain", "add", "example.com")
	f.run(0, "ingress", "slot", "add", "web.example.com", "--cluster", "--target", "cluster-app/web")
	// A registry is no balance entry: the refusal names the command that places it.
	if _, diag := f.runBoth(2, "ingress", "slot", "add", "web.example.com", "--cluster", "--target", "registry/main"); !strings.Contains(diag, "sfcli ingress registry set") {
		t.Fatal(diag)
	}
	f.run(0, "ingress", "slot", "add", "web.example.com", "--cluster", "--target", "cluster-app/spare", "--weight", "10")
	f.run(0, "ingress", "slot", "add", "web.example.com/old/*", "--cluster", "--redirect", "https://web.example.com/{rest}", "--status", "301")
	f.run(0, "ingress", "slot", "set", "web.example.com", "--cluster", "--rotation", "weighted", "--entry", "cluster-app/web", "--weight", "90")
	f.run(0, "ingress", "slot", "switch", "web.example.com", "--cluster", "--off", "cluster-app/spare")
	f.run(0, "ingress", "slot", "disable", "web.example.com/old/*", "--cluster")
	out := f.run(0, "ingress", "tree", "--cluster")
	for _, want := range []string{"example.com", "web.example.com", "cluster-app/web w90", "cluster-app/spare w10 (off)", "/old/*", "redirect https://web.example.com/{rest}", "off"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q:\n%s", want, out)
		}
	}
	var view struct{ Slots map[string]tree.Slot }
	f.json(&view, "ingress", "tree", "--cluster", "web.example.com/old")
	if len(view.Slots) != 2 {
		t.Fatalf("json keeps every slot: %+v", view)
	}
	if out := f.run(0, "ingress", "tree", "--cluster", "web.example.com/old"); strings.Contains(out, "cluster-app/web") || !strings.Contains(out, "/old/*") {
		t.Fatalf("ADDR filter:\n%s", out)
	}
	f.run(0, "ingress", "slot", "remove", "web.example.com", "--cluster", "--entry", "cluster-app/spare")
	f.run(0, "ingress", "slot", "remove", "web.example.com/old/*", "--cluster")
	if _, diag := f.runBoth(1, "ingress", "slot", "remove", "web.example.com/old/*", "--cluster"); !strings.Contains(diag, "no slot") {
		t.Fatal(diag)
	}
	f.run(2, "ingress", "slot", "add", "web.example.com", "--cluster")
	f.run(2, "ingress", "slot", "add", "web.example.com", "--cluster", "--target", "app/shop", "--static", "200")
	f.run(2, "ingress", "slot", "add", "a.example.com", "--cluster", "--target", "app/shop")
	f.run(2, "ingress", "slot", "add", "a.example.com", "--cluster", "--target", "nothing")
	f.run(2, "ingress", "slot", "set", "web.example.com", "--cluster", "--entry", "cluster-app/web")
	f.run(2, "ingress", "slot", "switch", "web.example.com", "--cluster")
	f.run(2, "ingress", "slot", "enable", "--cluster")
}

// port set writes a host's port group; registry set places a registry at
// its authority and secures a port other than 443 in the same change.
func TestIngressPortAndRegistryCommands(t *testing.T) {
	f := newCLIFixture(t)
	f.run(0, "ingress", "domain", "add", "example.com")
	f.run(0, "ingress", "port", "set", "web.example.com:8443", "--cluster", "--secured", "--protocols", "h2,http/1.1")
	var v struct{ Tree tree.Tree }
	f.json(&v.Tree, "ingress", "tree", "--cluster")
	a := tree.Address{Host: "web.example.com", Ports: []uint16{8443}, Path: "/"}
	if p := v.Tree.PortSettings(a, 8443); !p.Secured || len(p.Protocols) != 2 {
		t.Fatalf("port group %+v", v.Tree.Points)
	}
	// A second set changes only the flag given: :8443 stays secured.
	f.run(0, "ingress", "port", "set", "web.example.com:8443", "--cluster", "--protocols", "h2")
	f.json(&v.Tree, "ingress", "tree", "--cluster")
	if p := v.Tree.PortSettings(a, 8443); !p.Secured || len(p.Protocols) != 1 {
		t.Fatalf("merged port %+v", p)
	}
	f.run(0, "ingress", "port", "remove", "web.example.com:8443", "--cluster")
	// :80 and :443 write the host's default group: :80 gets Upgrade and
	// :443 stays secured (X8 step 6).
	f.run(0, "ingress", "port", "set", "web.example.com:80", "--cluster", "--upgrade")
	f.run(0, "ingress", "port", "set", "web.example.com:443", "--cluster", "--secured")
	f.run(0, "ingress", "port", "set", "web.example.com:80,443", "--cluster", "--protocols", "h2,http/1.1")
	f.json(&v.Tree, "ingress", "tree", "--cluster")
	def := tree.Address{Host: "web.example.com", Path: "/"}
	if p := v.Tree.PortSettings(def, 80); p.Secured || p.Upgrade == nil || !*p.Upgrade {
		t.Fatalf(":80 %+v", p)
	}
	if p := v.Tree.PortSettings(def, 443); !p.Secured || len(p.Protocols) != 2 {
		t.Fatalf(":443 %+v", p)
	}
	f.run(0, "ingress", "port", "remove", "web.example.com", "--cluster")
	// A slot on host:443/ makes that group with :443 secured (X8 step 7).
	f.run(0, "ingress", "slot", "add", "tls.example.com:443/", "--cluster", "--static", "200")
	f.json(&v.Tree, "ingress", "tree", "--cluster")
	if p := v.Tree.PortSettings(tree.Address{Host: "tls.example.com", Ports: []uint16{443}, Path: "/"}, 443); !p.Secured {
		t.Fatalf("slot group :443 %+v", p)
	}
	f.run(2, "ingress", "port", "set", "web.example.com:8443/x", "--cluster")
	f.run(2, "ingress", "port", "set", "web.example.com:8443", "--cluster", "--protocols", "spdy")
	// No such registry: the plan refuses and nothing is sent.
	if _, diag := f.runBoth(1, "ingress", "registry", "set", "reg.example.com:5443", "--cluster", "--registry", "nope"); !strings.Contains(diag, "INGRESS_REGISTRY_UNKNOWN") {
		t.Fatal(diag)
	}
	f.run(2, "ingress", "registry", "set", "reg.example.com:5443", "--cluster")
	f.run(2, "ingress", "registry", "set", "reg.example.com/v2", "--cluster", "--registry", "main")
}

func TestRegistryPlace(t *testing.T) {
	for in, want := range map[string]struct {
		kind string
		port uint16
	}{
		"reg.example.com":      {tree.PointHost, 443},
		"reg.example.com:443":  {tree.PointHost, 443},
		"reg.example.com:5443": {tree.PointPort, 5443},
	} {
		_, kind, port, err := registryPlace(in)
		if err != nil || kind != want.kind || port != want.port {
			t.Errorf("%s: %s %d %v", in, kind, port, err)
		}
	}
	for _, bad := range []string{"reg.example.com/v2", "reg.example.com:5443,6443"} {
		if _, _, _, err := registryPlace(bad); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}

func TestParseIngressTarget(t *testing.T) {
	for in, want := range map[string]tree.Target{
		"app/shop/api:8080":     {Kind: "app", Tenant: "team", Name: "shop", Service: "api", Port: 8080},
		"standalone/landing:80": {Kind: "standalone", Tenant: "team", Name: "landing", Port: 80},
		"cluster-app/web":       {Kind: "cluster-app", Name: "web"},
	} {
		got, err := parseIngressTarget(in, "team")
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v %v", in, got, err)
		}
		if ingressTargetText(got) != in {
			t.Errorf("%s: text %q", in, ingressTargetText(got))
		}
	}
	for _, bad := range []string{"app", "app/", "vm/x", "registry/main/svc", "app/shop:0", "app/shop:x"} {
		if _, err := parseIngressTarget(bad, "team"); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	if id, err := ingressEntryID("e-0011", "team"); err != nil || id != "e-0011" {
		t.Fatal(id, err)
	}
}

// placement set puts a mappable on chosen ingress nodes and gateways (X8
// step 8); clear takes it off again.
func TestIngressPlacementCommand(t *testing.T) {
	f := newCLIFixture(t)
	f.run(0, "ingress", "domain", "add", "example.com")
	f.run(0, "ingress", "placement", "set", "example.com", "--cluster", "--on", "node-a:external")
	var v struct{ Tree tree.Tree }
	f.json(&v.Tree, "ingress", "tree", "--cluster")
	pt := v.Tree.Points[tree.PointID(tree.PointHost, tree.Address{Host: "example.com"})]
	if len(pt.Placement) != 1 || pt.Placement[0] != (tree.Place{Node: "node-a", Gateway: "external"}) {
		t.Fatalf("placement %+v", pt)
	}
	if out := f.run(0, "ingress", "tree", "--cluster"); !strings.Contains(out, "example.com (placement node-a:external)") {
		t.Fatal("tree does not show the placement:\n" + out)
	}
	f.run(0, "ingress", "placement", "clear", "example.com", "--cluster")
	f.json(&v.Tree, "ingress", "tree", "--cluster")
	if pt := v.Tree.Points[tree.PointID(tree.PointHost, tree.Address{Host: "example.com"})]; len(pt.Placement) != 0 {
		t.Fatalf("cleared %+v", pt)
	}
	f.run(2, "ingress", "placement", "set", "example.com", "--cluster", "--on", "vps1:wan")
	f.run(2, "ingress", "placement", "set", "example.com", "--cluster")
}
