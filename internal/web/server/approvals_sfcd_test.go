// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/ingress/tree"
)

// sfcd's items join the list once per Key (the cluster level and the
// tenant both answer a route host request); a decision signs the item's
// own command with its Revision, and a secret-group item has no deny.
func TestApprovalsSfcdItems(t *testing.T) {
	f, fake := newFakeFixture(t)
	fakeLogin(t, f, "admin")
	q, _ := json.Marshal(control.IngressTreeChange{Scope: "shop", Ops: []tree.Op{{Op: tree.OpDomainApprove, Address: "a.example.com"}}})
	dq, _ := json.Marshal(control.IngressTreeChange{Scope: "shop", Ops: []tree.Op{{Op: tree.OpDomainReject, Address: "a.example.com"}}})
	host := control.Approval{Kind: control.ApprovalIngressHost, ID: "shop/a.example.com", Scope: control.ApprovalScope{Level: "tenant", Tenant: "shop"},
		Subject: "host a.example.com", State: control.ApprovalPending, Deciders: control.ApprovalDeciders{Role: "system-admin"}, Proof: "none",
		CanDecide: true, Revision: 7, Approve: &control.ApprovalCommand{Action: control.IngressTreeChangeAction, Payload: q},
		Deny: &control.ApprovalCommand{Action: control.IngressTreeChangeAction, Payload: dq}}
	route := control.Approval{Kind: control.ApprovalNetworkRoute, ID: "shop/r1", Scope: control.ApprovalScope{Level: "tenant", Tenant: "shop"},
		State: control.ApprovalPending, Deciders: control.ApprovalDeciders{Role: "tenant", Tenant: "other"}, Proof: "none", Revision: 3,
		Waiting: []control.ApprovalWait{{Kind: "route"}}}
	group := control.Approval{Kind: control.ApprovalSecretGroup, ID: "shop/web/abcd", Scope: control.ApprovalScope{Level: "app", Tenant: "shop", App: "web"},
		State: control.ApprovalPending, Deciders: control.ApprovalDeciders{Role: "password"}, Proof: "password", CanDecide: true, Revision: 9,
		Groups: []control.ApprovalGroup{{Realm: "shop", Group: "db", Services: []string{"api"}}}}
	fake.SetApprovals("", []control.Approval{host})
	fake.SetApprovals("shop", []control.Approval{host, route, group})

	code, out := f.do("GET", "/api/v1/approvals?kind=ingress-host&kind=network-route&kind=secret-group", nil)
	items, _ := out["items"].([]any)
	if code != 200 || len(items) != 3 {
		t.Fatalf("list: %d %v", code, out)
	}
	byKind := map[string]map[string]any{}
	for _, x := range items {
		it := x.(map[string]any)
		byKind[it["kind"].(string)] = it
	}
	if h := byKind["ingress-host"]; h["revision"] != float64(7) || h["approve"].(map[string]any)["action"] != control.IngressTreeChangeAction ||
		h["deciders"].([]any)[0].(map[string]any)["role"] != "system-admin" {
		t.Fatalf("host: %v", h)
	}
	if r := byKind["network-route"]; r["canDecide"] != false || r["approve"] != nil || len(r["waiting"].([]any)) != 1 {
		t.Fatalf("route: %v", r)
	}
	if g := byKind["secret-group"]; g["proof"] != "password" || g["groups"].([]any)[0].(map[string]any)["group"] != "db" {
		t.Fatalf("group: %v", g)
	}
	if code, out := f.do("GET", "/api/v1/t/shop/approvals?kind=network-route", nil); code != 200 || len(out["items"].([]any)) != 1 {
		t.Fatalf("tenant list: %d %v", code, out)
	}

	const op = "dcb2c3d4-0000-4000-8000-0000000000a1"
	if code, out := f.do("POST", "/api/v1/approvals/ingress-host/shop%2Fa.example.com/approve", map[string]any{"opId": op, "expected": 6}); code != 409 || errCode(out) != "approval-changed" {
		t.Fatalf("stale: %d %v", code, out)
	}
	if code, out := f.do("POST", "/api/v1/approvals/network-route/shop%2Fr1/approve", map[string]any{"opId": op, "expected": 3}); code != 403 {
		t.Fatalf("not mine: %d %v", code, out)
	}
	code, out = f.do("POST", "/api/v1/approvals/ingress-host/shop%2Fa.example.com/approve", map[string]any{"opId": op, "expected": 7})
	if opState(t, code, out) != "applied" {
		t.Fatalf("approve: %d %v", code, out)
	}
	// The same opId gives the same op back, though the item has moved on.
	if code, out := f.do("POST", "/api/v1/approvals/ingress-host/shop%2Fa.example.com/approve", map[string]any{"opId": op, "expected": 7}); opState(t, code, out) != "applied" {
		t.Fatalf("replay: %d %v", code, out)
	}
	code, out = f.do("GET", "/api/v1/approvals?state=approved", nil)
	if items := out["items"].([]any); code != 200 || len(items) != 1 || items[0].(map[string]any)["decision"].(map[string]any)["by"] == "" {
		t.Fatalf("approved: %d %v", code, out)
	}

	if code, out := f.do("POST", "/api/v1/approvals/secret-group/shop%2Fweb%2Fabcd/deny", map[string]any{"expected": 9}); code != 422 || errCode(out) != "approval-no-deny" {
		t.Fatalf("group deny: %d %v", code, out)
	}
	if code, out := f.do("POST", "/api/v1/approvals/secret-group/shop%2Fweb%2Fabcd/approve", map[string]any{"expected": 9, "passwords": map[string]string{"shop/other": "x"}}); code != 422 {
		t.Fatalf("group no password: %d %v", code, out)
	}
}
