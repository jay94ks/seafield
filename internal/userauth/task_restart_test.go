// SPDX-License-Identifier: Apache-2.0

package userauth

import (
	"github.com/jay94ks/seafield/internal/userauth/api"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/containerops"
)

func TestTaskRestartRequestDoesNotSmuggleOtherMethodSelectors(t *testing.T) {
	q := control.TaskRestartQuery{Selection: containerops.Selection{App: "app", Service: "web"}}
	if !typedRequest(t, api.TaskRestartPlanMethod, api.TaskRestartPlanQuery{Tenant: "tenant", TaskRestartQuery: q}).validShape() {
		t.Fatal("typed plan rejected")
	}
	for _, bad := range []Request{
		typedRequest(t, api.TaskRestartPlanMethod, api.TaskRestartPlanQuery{TaskRestartQuery: q}),
		typedRequest(t, api.TaskRestartPlanMethod, api.TaskRestartPlanQuery{Tenant: "tenant"}),
		typedRequest(t, api.TaskRestartPlanMethod, api.TaskRestartPlanQuery{Tenant: "tenant", TaskRestartQuery: control.TaskRestartQuery{Selection: q.Selection, Operation: "restart-1"}}),
	} {
		if bad.validShape() {
			t.Fatal("unrelated selector accepted")
		}
	}
	foreign := typedRequest(t, api.TaskRestartPlanMethod, api.TaskRestartPlanQuery{Tenant: "tenant", TaskRestartQuery: q})
	foreign.Method = "whoami"
	if foreign.validShape() {
		t.Fatal("plan params accepted by another method")
	}
	status := api.TaskRestartStatusQuery{Tenant: "tenant", TaskRestartQuery: control.TaskRestartQuery{Selection: containerops.Selection{App: "app"}, Operation: "restart-1"}}
	if !typedRequest(t, api.TaskRestartStatusMethod, status).validShape() {
		t.Fatal("original status selector rejected")
	}
	status.Selection.Service = "web"
	if typedRequest(t, api.TaskRestartStatusMethod, status).validShape() {
		t.Fatal("status could reselect a target")
	}
}
