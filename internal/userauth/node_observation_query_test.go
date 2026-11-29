// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"encoding/json"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"testing"
)

func TestRaftStatusIsATypedLocalMethod(t *testing.T) {
	r := Request{Schema: 1, Method: api.RaftStatusMethod.Name, Params: json.RawMessage(`{"After":"cursor"}`)}
	if !r.validShape() || !r.localMethod() || !methodRules[r.Method].ingress {
		t.Fatal("raft-status is not a typed local ingress method")
	}
	for _, params := range []string{`{"Tenant":"tenant"}`, `{"Node":"node-a"}`} {
		if (Request{Schema: 1, Method: api.RaftStatusMethod.Name, Params: json.RawMessage(params)}).validShape() {
			t.Fatal("foreign raft-status selector accepted", params)
		}
	}
	if (Request{Schema: 1, Method: "whoami", Params: json.RawMessage(`{}`)}).localMethod() {
		t.Fatal("a leader method became local")
	}
}

// Observation pages are typed methods: each carries only its own selector.
func TestNodeObservationMethodsAreTyped(t *testing.T) {
	valid := map[string]string{
		"node-summary":      `{"Tenant":"tenant","Node":"node-a"}`,
		"node-disks":        `{"After":"cursor"}`,
		"mesh-links":        `{"Tenant":"tenant"}`,
		"node-tenant-usage": `{"Node":"node-a"}`,
	}
	for method, params := range valid {
		r := Request{Schema: 1, Method: method, Params: json.RawMessage(params)}
		if _, typed, ok := r.typedMethod(); !typed || !ok || !r.validShape() {
			t.Fatal("valid observation request refused", method, params)
		}
	}
	for name, r := range map[string]Request{
		"usage without node": {Schema: 1, Method: "node-tenant-usage", Params: json.RawMessage(`{}`)},
		"usage with tenant":  {Schema: 1, Method: "node-tenant-usage", Params: json.RawMessage(`{"Tenant":"tenant","Node":"node-a"}`)},
		"bad node":           {Schema: 1, Method: "node-summary", Params: json.RawMessage(`{"Node":"../node"}`)},
		"foreign field":      {Schema: 1, Method: "node-disks", Params: json.RawMessage(`{"App":"app"}`)},
	} {
		if r.validShape() {
			t.Fatal(name, "accepted")
		}
	}
}
