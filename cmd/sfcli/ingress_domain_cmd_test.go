// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// Owner changes and waiting hosts are tree ops too: assign is a delegate,
// request a domain-request in the tenant's tree, approve and reject the
// cluster manager's decision.
func TestIngressDomainAssignRequestAndDecision(t *testing.T) {
	n := newGroup9Node(t)
	point := func(host string) (tree.Point, bool) {
		var v struct{ Points map[string]tree.Point }
		if err := json.Unmarshal([]byte(n.run(0, "--tenant", "", "ingress", "tree", "--cluster", "-o", "json")), &v); err != nil {
			t.Fatal(err)
		}
		p, ok := v.Points[tree.PointID(tree.PointHost, tree.Address{Host: host})]
		return p, ok
	}
	n.run(0, "--tenant", "", "ingress", "domain", "add", "example.com")
	n.run(0, "--tenant", "", "ingress", "domain", "assign", "example.com", "--owner", "shop")
	if p, _ := point("example.com"); p.Owner != (tree.Owner{Kind: tree.OwnerTenant, Tenant: "shop"}) {
		t.Fatalf("assign --owner %+v", p)
	}
	n.run(0, "--tenant", "", "ingress", "domain", "assign", "example.com", "--cluster")
	if p, _ := point("example.com"); p.Owner.Kind != tree.OwnerCluster {
		t.Fatalf("assign --cluster %+v", p)
	}
	for _, args := range [][]string{
		{"--tenant", "", "ingress", "domain", "assign", "example.com"},
		{"--tenant", "", "ingress", "domain", "assign", "example.com", "--owner", "shop", "--cluster"},
		{"--tenant", "", "ingress", "domain", "assign", "example.com", "--owner", "Bad Name"},
		{"--tenant", "shop", "ingress", "domain", "assign", "example.com", "--cluster"},
		{"ingress", "domain", "request", "www.example.com/path"},
		{"--tenant", "shop", "ingress", "domain", "approve", "www.example.com"},
	} {
		n.run(2, args...)
	}

	n.run(0, "ingress", "domain", "request", "www.example.com")
	if p, ok := point("www.example.com"); !ok || !p.Pending || p.Owner.Tenant != "shop" {
		t.Fatalf("request %+v", p)
	}
	// Asking again is said so, not refused as taken (lab 2026-12-03).
	if out := n.run(0, "ingress", "domain", "request", "www.example.com"); !strings.Contains(out, "already asked for www.example.com") {
		t.Fatal("request again", out)
	}
	n.run(0, "--tenant", "", "ingress", "domain", "approve", "www.example.com")
	if p, ok := point("www.example.com"); !ok || p.Pending {
		t.Fatalf("approve %+v", p)
	}
	n.run(1, "--tenant", "", "ingress", "domain", "approve", "www.example.com")
	if out := n.run(0, "ingress", "domain", "request", "www.example.com"); !strings.Contains(out, "already holds www.example.com") {
		t.Fatal("request a held host", out)
	}
	n.run(0, "ingress", "domain", "request", "api.example.com")
	n.run(0, "--tenant", "", "ingress", "domain", "reject", "api.example.com")
	if _, ok := point("api.example.com"); ok {
		t.Fatal("rejected request kept")
	}
}
