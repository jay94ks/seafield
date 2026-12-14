// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"strings"
	"testing"
)

// A redeploy whose only difference is one more ingress route on another
// server is applied in place: every existing step is kept (so no Task gets a
// new generation), the new server's listener step is the only creation, no
// replacement plan is made, and Begin has nothing to refuse
// (inventory.go beginWith: Replace/Remove/MoveRequired => TRANSITION_REQUIRED).
func TestRouteOnlyRedeployKeepsEveryTask(t *testing.T) {
	route := func(host, node string) IngressRouteDeclaration {
		return IngressRouteDeclaration{Host: host, Service: "web", Port: 8080, HealthPath: "/readyz", Node: node, Gateway: "local"}
	}
	inventory, target, _, _ := replacementEditFixtureWith(t, nil, func(input Compose) {
		input.Sfc.Ingress.Routes = append(input.Sfc.Ingress.Routes, route("other.test", "node-b"))
	}, func(i *IngressDeclaration) {
		i.Host, i.Gateway = "", ""
		i.Backend.Service, i.Backend.Port, i.Backend.HealthPath = "", 0, ""
		i.Routes = []IngressRouteDeclaration{route("app.test", "node-a")}
	})
	changes, err := inventory.changes(target, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	created := 0
	for _, c := range changes {
		switch {
		case c.Action == "Create" && strings.HasPrefix(c.Key, "ingress/app/") && strings.HasSuffix(c.Key, "/http/node-b"):
			created++
		case c.Action != "Keep":
			t.Fatal("a route-only redeploy touched an existing step", c.Key, c.Action, c.Reason)
		}
		if strings.Contains(c.Key, "/task/") && c.Action != "Keep" {
			t.Fatal("a Task would get a new generation", c.Key)
		}
	}
	if created != 1 {
		t.Fatal("the new route's listener step is the one creation", created)
	}
	plan, err := inventory.DeploySurgePlan(target, false)
	if err != nil || plan != nil {
		t.Fatal("a route-only redeploy needs no replacement plan", plan, err)
	}
}
