// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"strings"
	"testing"
)

// Z2: a redeploy that changes only resource limits and labels keeps every
// web container: no retirement, the Tasks are updated in place.
func TestSettingsOnlyRedeployUpdatesTasksInPlace(t *testing.T) {
	x := redeployedFixture(t, nil, func(input *Compose) {
		web := input.Services["web"]
		web.CPUs, web.Labels = "0.25", map[string]string{"team": "web"}
		input.Services["web"] = web
	}, nil)
	if _, retiring := x.a.Retirement(); retiring || x.e.d.Replacement != nil {
		t.Fatal("settings change stopped a container")
	}
	changes, err := x.a.Changes(x.b, false)
	if err != nil {
		t.Fatal(err)
	}
	updated := 0
	for _, c := range changes {
		switch {
		case c.Action == "RuntimeUpdate" && strings.HasPrefix(c.Key, "workload/task/"):
			updated++
			if c.Interruption != "" {
				t.Fatal("in-place settings update reported an interruption", c)
			}
			if !strings.Contains(c.Reason, "(cpus 0.5 → 0.25)") {
				t.Fatal("the diff does not name the setting it applies in place:", c.Reason)
			}
		case c.Action != "Keep" && c.Action != "RuntimeUpdate":
			t.Fatal("settings change replaced", c.Key, c.Action, c.Reason)
		}
	}
	if updated != 2 {
		t.Fatalf("%d Tasks updated in place, want 2: %+v", updated, changes)
	}
}

// Z8: changing the instance count creates or removes only the instances it
// adds or drops; the instances that stay are kept as they are.
func TestInstanceCountChangeKeepsRemainingInstances(t *testing.T) {
	x := redeployedFixture(t, nil, func(input *Compose) {
		web := input.Services["web"]
		web.Sfc.PerNode = 2
		input.Services["web"] = web
	}, nil)
	if _, retiring := x.a.Retirement(); retiring || x.e.d.Replacement != nil {
		t.Fatal("scaling up stopped a container")
	}
	changes, err := x.a.Changes(x.b, false)
	if err != nil {
		t.Fatal(err)
	}
	created := 0
	for _, c := range changes {
		if !strings.HasPrefix(c.Key, "workload/task/") {
			continue
		}
		switch {
		case strings.HasSuffix(c.Key, "/r1") && c.Action != "Keep":
			t.Fatal("a remaining instance was touched", c.Key, c.Action, c.Reason)
		case strings.HasSuffix(c.Key, "/r2"):
			if c.Action != "Create" {
				t.Fatal("added instance not created", c.Key, c.Action)
			}
			created++
		}
	}
	if created != 2 {
		t.Fatalf("%d instances created, want 2: %+v", created, changes)
	}
}
