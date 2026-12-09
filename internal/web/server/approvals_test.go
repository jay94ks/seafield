// SPDX-License-Identifier: Apache-2.0

package server

import (
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/web/store"
)

// The approvals list gathers a coordinator proposal and an incident waiting
// for approval; a decision is checked against the item's revision and goes
// through the kind's own route.
func TestApprovals(t *testing.T) {
	f, _ := newFakeFixture(t)
	fakeLogin(t, f, "admin")
	now := time.Now()
	p := &store.AIProposal{ID: "p-1", User: "u-admin", Conversation: "c-1", Title: "클러스터 방화벽 정책 drop", Tool: "cluster_firewall_set", Action: "set-cluster-firewall",
		Method: "POST", Path: "/api/v1/firewall", Body: []byte(`{"revision":0,"policy":"drop"}`), Impact: "모든 노드의 기본 정책이 drop이 된다",
		BasisHash: "0123456789abcdef0123456789abcdef", CreatedAt: now.Add(-time.Minute), ExpiresAt: now.Add(time.Hour), State: store.ProposalPending}
	if err := f.srv.opt.Store.PutAIProposal(p); err != nil {
		t.Fatal(err)
	}
	in := &store.Incident{ID: "inc-a1", Scope: "cluster", Signal: "node-unreachable", Title: "노드 연결 끊김", State: "open", At: now, LastSignal: now,
		Decision: store.IncidentDecision{Kind: "pending", ExpiresAt: now.Add(time.Hour)}, Approval: &store.IncidentApproval{Title: "x", BasisHash: "fedcba9876543210fedcba9876543210"},
		Timeline: []store.IncidentEntry{}}
	if err := f.srv.opt.Store.PutIncident(in); err != nil {
		t.Fatal(err)
	}
	code, out := f.do("GET", "/api/v1/approvals", nil)
	items, _ := out["items"].([]any)
	if code != 200 || len(items) != 2 {
		t.Fatalf("list: %d %v", code, out)
	}
	byKind := map[string]map[string]any{}
	for _, x := range items {
		it := x.(map[string]any)
		byKind[it["kind"].(string)] = it
		if it["state"] != "pending" || it["canDecide"] != true || it["revision"] == float64(0) {
			t.Fatalf("item: %v", it)
		}
	}
	ai, inc := byKind["ai-change"], byKind["incident-action"]
	if ai == nil || inc == nil || ai["requestedBy"] != "ai" || inc["scope"].(map[string]any)["level"] != "cluster" {
		t.Fatalf("kinds: %v", byKind)
	}
	if code, out := f.do("GET", "/api/v1/t/shop/approvals", nil); code != 200 || len(out["items"].([]any)) != 0 {
		t.Fatalf("tenant list: %d %v", code, out)
	}
	if code, out := f.do("POST", "/api/v1/approvals/ai-change/p-1/approve", map[string]any{"opId": "dcb2c3d4-0000-4000-8000-000000000001", "expected": 1}); code != 409 || errCode(out) != "approval-changed" {
		t.Fatalf("stale: %d %v", code, out)
	}
	if code, out := f.do("POST", "/api/v1/approvals/ai-change/p-1/approve", map[string]any{"opId": "dcb2c3d4-0000-4000-8000-000000000001", "expected": ai["revision"]}); opState(t, code, out) != "applied" {
		t.Fatalf("approve: %d %v", code, out)
	}
	if code, out := f.do("POST", "/api/v1/approvals/incident-action/inc-a1/deny", map[string]any{"expected": inc["revision"], "reason": "사람이 직접 처리"}); code != 204 {
		t.Fatalf("deny: %d %v", code, out)
	}
	code, out = f.do("GET", "/api/v1/approvals?state=all", nil)
	states := map[string]any{}
	for _, x := range out["items"].([]any) {
		it := x.(map[string]any)
		states[it["kind"].(string)] = it["state"]
	}
	if code != 200 || states["ai-change"] != "approved" || states["incident-action"] != "denied" {
		t.Fatalf("after: %d %v", code, states)
	}
	if code, out := f.do("GET", "/api/v1/approvals", nil); len(out["items"].([]any)) != 0 {
		t.Fatalf("pending after: %d %v", code, out)
	}
	if code, _ := f.do("POST", "/api/v1/approvals/route/x/approve", map[string]any{"expected": 1}); code != 404 {
		t.Fatalf("unknown kind: %d", code)
	}
}
