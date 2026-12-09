// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/registry"
	"github.com/jay94ks/seafield/internal/userauth/api"
	"github.com/jay94ks/seafield/internal/workload/volumes"
)

func TestOperationRefusalNamesBookAndRevisions(t *testing.T) {
	op := control.UserOperation{RootRevision: 7, Change: control.Change{Action: "rotate-ledger", Expected: 3}}
	if OperationRefusal(op, state.Result{Code: state.Applied, Revision: 9}) != nil {
		t.Fatal("an applied result has no refusal")
	}
	r := OperationRefusal(op, state.Result{Code: state.ConditionFailed, Revision: 9})
	if r == nil || !r.Valid() || r.Code != api.RefuseRevisionDiffers || r.Target.Book != control.StorageKey || r.Target.Want != 7 || r.Target.Have != 9 {
		t.Fatalf("root moved: %+v", r)
	}
	if !strings.Contains(r.Text(), "(sent revision 7, now 9)") {
		t.Fatal(r.Text())
	}
	r = OperationRefusal(op, state.Result{Code: state.ConditionFailed, Revision: 7})
	if r == nil || !r.Valid() || r.Code != api.RefuseRecordChanged || r.Target.Want != 3 || r.Target.Have != 0 {
		t.Fatalf("record changed: %+v", r)
	}
	if text := r.Text(); !strings.Contains(text, "(sent revision 3)") || strings.Contains(text, "now") {
		t.Fatal(text)
	}
}

func TestOperationRefusalNamesTheVolumeStillBeingCreated(t *testing.T) {
	payload, _ := json.Marshal(control.RegistryPut{Spec: registry.Specification{Volume: volumes.Scope{Tenant: "t", ID: "regvol"}}})
	op := control.UserOperation{Change: control.Change{Action: "put-registry", Payload: payload}}
	r := OperationRefusal(op, state.Result{Code: state.RegistryVolumeNotReady})
	if r == nil || !r.Valid() || r.Code != api.RefuseVolumeNotReady || r.Target == nil || r.Target.Name != "regvol" || !strings.Contains(r.Text(), "volume regvol") {
		t.Fatalf("%+v", r)
	}
}
