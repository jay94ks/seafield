// SPDX-License-Identifier: Apache-2.0

package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/ingress"
)

func TestIngressHealthAnswerFitsItsBudget(t *testing.T) {
	var asks []healthOwner
	var answers []ownerAnswer[ingressHealthSeen]
	for i := range 6 {
		node := fmt.Sprintf("node-%d", i)
		asks = append(asks, healthOwner{Node: node})
		result := control.IngressHealthResult{Schema: 1, Node: node, Action: "list"}
		for n := range 20 {
			result.Down = append(result.Down, ingress.BackendDown{Key: fmt.Sprint(n), Tenant: "shop"})
		}
		answers = append(answers, ownerAnswer[ingressHealthSeen]{Page: ingressHealthSeen{IngressHealthResult: result}})
	}
	answers[1] = ownerAnswer[ingressHealthSeen]{Silent: control.IngressSilentDisconnected}
	answers[2] = ownerAnswer[ingressHealthSeen]{Err: errors.New("refused")}
	size := func(l control.IngressHealthList) int { raw, _ := json.Marshal(l); return len(raw) }
	whole := ingressHealthAnswer(asks, answers, false, 1<<20)
	if len(whole.Nodes) != 5 || len(whole.Silent) != 1 || whole.Next != "" || whole.Nodes[1].Code != "INGRESS_HEALTH_UNAVAILABLE" {
		t.Fatalf("%+v", whole)
	}
	cut := ingressHealthAnswer(asks, answers, false, size(whole)/2)
	covered := len(cut.Nodes) + len(cut.Silent)
	if covered == 0 || covered >= 6 || cut.Next != asks[covered-1].Node || size(cut) > size(whole)/2+32 {
		t.Fatal(covered, cut.Next, size(cut))
	}
	// One node alone over the budget: shortened and named, never empty.
	one := ingressHealthAnswer(asks[:1], answers[:1], false, 400)
	if len(one.Nodes) != 1 || len(one.Truncated) != 1 || len(one.Nodes[0].Down) >= 20 || one.Next != "" {
		t.Fatalf("%+v", one)
	}
	if limited := ingressHealthAnswer(asks[:1], []ownerAnswer[ingressHealthSeen]{{Page: ingressHealthSeen{IngressHealthResult: control.IngressHealthResult{Schema: 1, Node: "node-0", Action: "list"}}}}, true, 1<<20); len(limited.Nodes) != 0 {
		t.Fatal("a limited account sees a node with nothing down", limited)
	}
}

// A node holding very many backends down answers in a frame that can be
// sent, and the answer names it as shortened.
func TestIngressHealthOwnerReplyFitsItsFrame(t *testing.T) {
	result := control.IngressHealthResult{Schema: 1, Node: "node-0", Action: "list"}
	for n := range 4000 {
		result.Down = append(result.Down, ingress.BackendDown{Key: fmt.Sprint(n), Tenant: "shop", App: "web", Service: "web", Backend: fmt.Sprint("backend-", n), At: 1 << 40})
	}
	frame := func(v any) error {
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return managementFrame(t, data)
	}
	if frame(result) == nil {
		t.Fatal("the fixture does not exceed a frame")
	}
	seen := fitIngressHealth(result, ingressOwnerBudget)
	if err := frame(seen); err != nil || !seen.Truncated || len(seen.Down) == 0 {
		t.Fatal(err, seen.Truncated, len(seen.Down))
	}
	answer := ingressHealthAnswer([]healthOwner{{Node: "node-0"}}, []ownerAnswer[ingressHealthSeen]{{Page: seen}}, false, ingressListBudget)
	if len(answer.Nodes) != 1 || !slices.Equal(answer.Truncated, []string{"node-0"}) {
		t.Fatal(len(answer.Nodes), answer.Truncated)
	}
}
