// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
)

// One app's failure is reported as that app's; every app of the server
// failing, two or more of them, is the server's.
func TestAllAppsFailingIsTheServers(t *testing.T) {
	work := func(app string) appWorkload {
		return appWorkload{app: control.AppView{Tenant: "shop", App: app}, step: deployment.Step{Key: app, Kind: "task"}}
	}
	for _, c := range []struct {
		name    string
		apps    []string
		failing map[string]bool
		server  bool
	}{
		{"one of two", []string{"a", "b"}, map[string]bool{"a": true}, false},
		{"the only app", []string{"a"}, map[string]bool{"a": true}, false},
		{"both", []string{"a", "b"}, map[string]bool{"a": true, "b": true}, true},
	} {
		var works []appWorkload
		for _, a := range c.apps {
			works = append(works, work(a))
		}
		_, err := (&Runtime{}).walkAppWorkloads(context.Background(), works, func(w appWorkload) (bool, error) {
			if c.failing[w.app.App] {
				return false, errors.New("boom")
			}
			return false, nil
		})
		server := false
		for _, cause := range failureCauses(passStep("managed", err)) {
			server = server || cause.App == ""
		}
		if server != c.server {
			t.Errorf("%s: server cause %v: %+v", c.name, server, failureCauses(passStep("managed", err)))
		}
	}
}

// A failure beside an app's in the same step is not taken for the app's.
func TestFailureBesideAnAppsStaysTheServers(t *testing.T) {
	err := passStep("managed", errors.Join(&appFailure{tenant: "shop", app: "a", err: errors.New("x")}, errors.New("isolation failed")))
	got := failureCauses(err)
	if len(got) != 2 || got[0].App != "a" || got[1].App != "" {
		t.Fatalf("%+v", got)
	}
}
