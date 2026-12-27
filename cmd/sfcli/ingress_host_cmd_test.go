// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

func TestIngressAliasCertAndSlotLimitCommands(t *testing.T) {
	f := newCLIFixture(t)
	f.run(0, "ingress", "domain", "add", "example.com")
	f.run(0, "ingress", "slot", "add", "web.example.com/api", "--cluster", "--target", "cluster-app/web")
	read := func() (tree.Point, tree.Slot) {
		var view struct {
			Points map[string]tree.Point
			Slots  map[string]tree.Slot
		}
		f.json(&view, "ingress", "tree", "--cluster")
		a, err := tree.ParseAddress("web.example.com/api")
		if err != nil {
			t.Fatal(err)
		}
		return view.Points[tree.PointID(tree.PointHost, tree.Address{Host: "web.example.com"})], view.Slots[tree.SlotID(a, false, "")]
	}

	f.run(0, "ingress", "alias", "add", "web.example.com", "www", "--cluster")
	var names []string
	f.json(&names, "ingress", "alias", "list", "web.example.com", "--cluster")
	if p, _ := read(); !slices.Equal(p.Aliases, []string{"www"}) || !slices.Equal(names, []string{"www.web.example.com"}) {
		t.Fatal("alias", p.Aliases, names)
	}
	f.run(0, "ingress", "alias", "remove", "web.example.com", "www", "--cluster")
	if p, _ := read(); len(p.Aliases) != 0 {
		t.Fatal("alias removed", p.Aliases)
	}
	f.run(2, "ingress", "alias", "add", "web.example.com/api", "www", "--cluster")

	f.run(2, "ingress", "cert", "set", "web.example.com", "serial=04", "--cluster")
	f.run(0, "ingress", "cert", "set", "web.example.com", "host=web.example.com,ecdsa", "issuer=CN=R11,O=Test,serial=04ab", "--cluster")
	want := []tree.CertSelector{{Host: "web.example.com", Family: "ecdsa"}, {Issuer: "CN=R11,O=Test", Serial: "04ab"}}
	if p, _ := read(); !slices.Equal(p.Certificates, want) {
		t.Fatalf("certificates %+v", p.Certificates)
	}
	f.run(0, "ingress", "cert", "clear", "web.example.com", "--cluster")
	if p, _ := read(); len(p.Certificates) != 0 {
		t.Fatal("cleared", p.Certificates)
	}

	limits := func() (l ingress.RouteLimits) {
		_, s := read()
		if len(s.Limits) != 0 {
			if err := json.Unmarshal(s.Limits, &l); err != nil {
				t.Fatal(err)
			}
		}
		return l
	}
	f.run(2, "ingress", "slot", "set", "web.example.com/api", "--cluster", "--request-timeout", "24h")
	f.run(0, "ingress", "slot", "set", "web.example.com/api", "--cluster", "--request-timeout", "24h", "--idle", "90s", "--requests", "64")
	if l := limits(); l != (ingress.RouteLimits{TimeoutMS: 24 * 3600_000, IdleMS: 90_000, ResponseMS: 10_000, BodyBytes: 8 << 20, Requests: 64}) {
		t.Fatalf("limits %+v", l)
	}
	// A value not given stays.
	f.run(0, "ingress", "slot", "set", "web.example.com/api", "--cluster", "--body", "100MiB", "--requests", "32")
	if l := limits(); l.TimeoutMS != 24*3600_000 || l.BodyBytes != 100<<20 || l.Requests != 32 {
		t.Fatalf("limits %+v", l)
	}
	f.run(2, "ingress", "slot", "set", "web.example.com/api", "--cluster", "--idle", "5s")
	f.run(2, "ingress", "slot", "set", "web.example.com/api", "--cluster", "--no-limits", "--idle", "90s")
	f.run(0, "ingress", "slot", "set", "web.example.com/api", "--cluster", "--no-limits")
	if _, s := read(); len(s.Limits) != 0 {
		t.Fatal("limits left", string(s.Limits))
	}
}
