// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/eventlog"
	"github.com/jay94ks/seafield/internal/web/store"
)

// lab X12 W2.4: sfcd names the task by its whole key, so an event's target
// is tenant/app/service/workload/task/tenant/app/service.
func TestIncidentRestartTaskWholeKey(t *testing.T) {
	exit := 1
	d := eventlog.Detail{Reason: "exit", ExitCode: &exit}
	tg := eventlog.Target{Tenant: "w14", App: "w14crash", Service: "c", Task: "workload/task/w14/w14crash/c"}
	if got := eventDetail(d); got != "exit 1" {
		t.Fatalf("detail: %q", got)
	}
	target := eventTarget(tg)
	def := &incidentActionDef{ID: "restart-task", Label: "restart"}
	in := &store.Incident{Tenant: "w14", App: "w14crash"}
	a, why := buildRestartTask(nil, context.Background(), incidentBuild{def: def, in: in, sig: store.IncidentSignal{Target: target}})
	if a == nil || why.Code != "" {
		t.Fatalf("not built: %v", why)
	}
	var body map[string]string
	if json.Unmarshal(a.Body, &body) != nil || body["service"] != "c" || body["instance"] != "workload/task/w14/w14crash/c" || !strings.Contains(a.Path, "/t/w14/apps/w14crash/") {
		t.Fatalf("action: %s %s", a.Path, a.Body)
	}
	// another app's task is not this incident's
	if a, _ := buildRestartTask(nil, context.Background(), incidentBuild{def: def, in: &store.Incident{Tenant: "w14", App: "other"}, sig: store.IncidentSignal{Target: target}}); a != nil {
		t.Fatal("built for another app")
	}
}
