// SPDX-License-Identifier: Apache-2.0

package control

import (
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
)

// A report of a cluster with app-ingress-line-close names it, so a re-planned
// deploy keeps the verdict; together with route-set it names both.
func TestLineCloseReportNamesItsFeature(t *testing.T) {
	r := AppProgress{Schema: 1, Tenant: "tenant", App: "web", Action: "resolve-images", RootRevision: 3, RouteSet: true, LineClose: true}
	cmd, err := r.Command()
	if err != nil {
		t.Fatal(err)
	}
	if !cmd.Uses(buildinfo.From(buildinfo.AppIngressLineCloseV1)) || !cmd.Uses(buildinfo.From(buildinfo.AppIngressRouteSetV1)) {
		t.Fatal("the report must name both verdicts")
	}
	r.LineClose = false
	plain, err := r.Command()
	if err != nil || plain.Uses(buildinfo.From(buildinfo.AppIngressLineCloseV1)) {
		t.Fatalf("an ordinary report names the feature: %v", err)
	}
}
