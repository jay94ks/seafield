// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"slices"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/refusal"
	"github.com/jay94ks/seafield/internal/userauth/api"
)

func TestRefusalCodesMatchAPI(t *testing.T) {
	got := slices.Clone(api.RefusalCodes)
	slices.Sort(got)
	if want := refusal.Codes(); !slices.Equal(got, want) {
		t.Fatalf("api.RefusalCodes = %v, refusal.Codes() = %v", got, want)
	}
}

func TestOperationRefusalNamesCommittedText(t *testing.T) {
	r := OperationRefusal(control.UserOperation{Change: control.Change{Action: "begin-app"}}, state.Result{Code: state.NotMet, Reason: refusal.ConsumerLimit.Text})
	if r == nil || r.Code != api.RefuseConsumerLimit || r.Reason != refusal.ConsumerLimit.Text {
		t.Fatalf("got %+v", r)
	}
	r = OperationRefusal(control.UserOperation{Change: control.Change{Action: "begin-app"}}, state.Result{Code: state.NotMet, Reason: "something unknown"})
	if r == nil || r.Code != api.RefuseConditionNotMet {
		t.Fatalf("got %+v", r)
	}
}

func TestOperationRefusalPrefersReceiptCode(t *testing.T) {
	op := control.UserOperation{Change: control.Change{Action: "begin-app"}}
	r := OperationRefusal(op, state.Result{Code: state.NotMet, Reason: "invalid committed control catalog", ReasonCode: api.RefuseConsumerNodeLimit})
	if r == nil || r.Code != api.RefuseConsumerNodeLimit {
		t.Fatalf("got %+v", r)
	}
}
