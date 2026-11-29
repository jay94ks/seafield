// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
)

// app show lists only the hosts this app's routes use, with their state.
func TestAppShowRouteHosts(t *testing.T) {
	requests := []control.HostRequest{
		{Tenant: "shop", Host: "a.example.net", State: control.HostPending, Apps: []string{"web", "api"}},
		{Tenant: "shop", Host: "b.example.net", State: control.HostDenied, Apps: []string{"api"}},
		{Tenant: "shop", Host: "c.example.net", State: control.HostOpen},
		{Tenant: "other", Host: "d.example.net", State: control.HostOpen, Apps: []string{"web"}},
	}
	got := routeHostsOf(requests, "shop", "web")
	if len(got) != 1 || got[0].Host != "a.example.net" || got[0].State != "pending" {
		t.Fatalf("%+v", got)
	}
	if !strings.HasPrefix(routeHostText(control.HostPending), "waiting for approval") || routeHostText(control.HostDenied) != "denied (closed)" {
		t.Fatal("state text")
	}
	raw, _ := json.Marshal(appShowView{AppView: control.AppView{App: "web"}, RouteHosts: got})
	if !strings.Contains(string(raw), `"App":"web"`) || !strings.Contains(string(raw), `"route_hosts":[{"host":"a.example.net","state":"pending"}]`) {
		t.Fatal(string(raw))
	}
}
