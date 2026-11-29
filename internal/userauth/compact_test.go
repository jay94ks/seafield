// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"encoding/json"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
)

func TestCompactUserRequestShapeCannotMixTenantOrOtherMethodSelectors(t *testing.T) {
	params, _ := json.Marshal(api.CompactPlanQuery{Selection: control.CompactSelection{Mode: "keep"}})
	base := Request{Schema: 1, Method: "raft-compact-plan", Params: params}
	if !base.validShape() {
		t.Fatal("typed compact plan rejected", string(params))
	}
	for _, edit := range []func(*Request){
		func(r *Request) { r.Params = nil },
		func(r *Request) { r.Method = "raft-compact-status" },
	} {
		bad := base
		edit(&bad)
		if bad.validShape() {
			t.Fatal("mixed compact authority selector accepted")
		}
	}
	status := Request{Schema: 1, Method: "raft-compact-status", Params: json.RawMessage(`{"Operation":"maint-1"}`)}
	if !status.validShape() {
		t.Fatal("original status rejected")
	}
	if bad := (Request{Schema: 1, Method: "raft-compact-status", Params: json.RawMessage(`{"Operation":"../maint"}`)}); bad.validShape() {
		t.Fatal("malformed original accepted")
	}
}

// A typed refusal may carry one symbolic input code.
func TestTypedRefusalCarriesInputCode(t *testing.T) {
	code, input, _ := cutRefusal(refuse("conflict", "COMPACT_VIEW_CHANGED"))
	if code != "conflict" || input != "COMPACT_VIEW_CHANGED" {
		t.Fatal(code, input)
	}
	if code, input, _ = cutRefusal("denied"); code != "denied" || input != "" {
		t.Fatal(code, input)
	}
	if code, input, _ = cutRefusal("conflict not/symbolic"); code != "conflict" || input != "" {
		t.Fatal(code, input)
	}
}
