// SPDX-License-Identifier: Apache-2.0

package control

import (
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
)

// A report that asks for route-set ingress updates names app-ingress-route-set
// so a cluster without it never applies the verdict; an ordinary report names no feature.
func TestRouteSetReportNamesItsFeature(t *testing.T) {
	r := AppProgress{Schema: 1, Tenant: "tenant", App: "web", Action: "resolve-images", RootRevision: 3, RouteSet: true}
	cmd, err := r.Command()
	if err != nil {
		t.Fatal(err)
	}
	if !cmd.Uses(buildinfo.From(buildinfo.AppIngressRouteSetV1)) {
		t.Fatal("a route-set report must name app-ingress-route-set")
	}
	r.RouteSet = false
	plain, err := r.Command()
	if err != nil || plain.Uses(buildinfo.From(buildinfo.AppIngressRouteSetV1)) {
		t.Fatalf("an ordinary report names the feature: %v", err)
	}
}
