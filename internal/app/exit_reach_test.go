// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"testing"

	"github.com/jay94ks/seafield/internal/deployment"
)

func TestExitReachNeedsASharedNetwork(t *testing.T) {
	step := func(key string, deps ...string) deployment.Step {
		s := deployment.Step{Key: key}
		for _, d := range deps {
			s.Dependencies = append(s.Dependencies, deployment.Dependency{Key: d})
		}
		return s
	}
	ended := deployment.TaskNetworks([]deployment.Step{step("web", "network/bridge/t/a/front/srv-a", "network/bridge/t/a/db/srv-a", "workload/volume/t/a/v")}, "web")
	other := deployment.TaskNetworks([]deployment.Step{step("pg", "network/bridge/t/a/db/srv-b")}, "pg")
	shared, err := exitSharedNetworks(ended, []map[string]string{other}, "a", "postgres")
	if err != nil || len(shared) != 1 || shared[0] != (exitShared{"network/bridge/t/a/db/srv-a", "postgres"}) {
		t.Fatal(shared, err)
	}
	if _, err := exitSharedNetworks(ended, []map[string]string{deployment.TaskNetworks([]deployment.Step{step("x", "network/bridge/t/b/back/srv-a")}, "x")}, "b", "x"); !errors.Is(err, errExitDenied) {
		t.Fatal(err)
	}
	for _, c := range []struct{ app, service, name, wantApp, wantService string }{
		{"", "db", "", "own", "db"}, {"data", "db", "", "data", "db"}, {"", "", "db.data.cluster.example", "data", "db"},
	} {
		app, service, err := exitName("own", c.app, c.service, c.name)
		if err != nil || app != c.wantApp || service != c.wantService {
			t.Fatal(c, app, service, err)
		}
	}
	if _, _, err := exitName("own", "", "", "example"); !errors.Is(err, errExitDenied) {
		t.Fatal(err)
	}
}

func TestExitResolveFailsOnlyWhenNothingAnswers(t *testing.T) {
	shared := []exitShared{{"one", "db"}, {"two", "db"}}
	silent := errors.New("not yet")
	answers := func(found map[string]bool) func(string, string) (bool, error) {
		return func(bridge, _ string) (bool, error) {
			if v, ok := found[bridge]; ok {
				return v, nil
			}
			return false, silent
		}
	}
	if r, err := exitResolve(shared, answers(map[string]bool{"two": true})); err != nil || !r.Found {
		t.Fatal(r, err)
	}
	if r, err := exitResolve(shared, answers(map[string]bool{"two": false})); err != nil || r.Found {
		t.Fatal(r, err)
	}
	if _, err := exitResolve(shared, answers(nil)); !errors.Is(err, silent) {
		t.Fatal(err)
	}
}
