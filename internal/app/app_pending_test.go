// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/reconcile"
)

func TestAppPendingIsQuietOnlyWhileFresh(t *testing.T) {
	r := &Runtime{}
	work := appWorkload{app: control.AppView{Tenant: "vt", App: "vt-lc"}, step: deployment.Step{Key: "task-1"}}
	pending := fmt.Errorf("task: %w", reconcile.ErrPending)
	if !r.appPendingQuiet(work, pending) || !r.appPendingQuiet(work, pending) {
		t.Fatal("a fresh pending step must retry quietly")
	}
	r.appPendingSince["vt/vt-lc/task-1"] = time.Now().Add(-2 * appPendingGrace)
	if r.appPendingQuiet(work, pending) {
		t.Fatal("a step pending for longer than the grace is stuck and must be reported")
	}
	if r.appPendingQuiet(work, errors.New("boom")) || len(r.appPendingSince) != 0 {
		t.Fatal("another error is reported and clears the clock")
	}
	if r.appPendingQuiet(work, nil) {
		t.Fatal("success is not pending")
	}
}

func TestCheckerRecentKeepsFailuresOverOldPasses(t *testing.T) {
	var rows []containerops.DetailCheck
	add := func(status string) { rows = append(rows, containerops.DetailCheck{Status: status}) }
	for range 5 {
		add("pass")
	}
	for range 3 {
		add("fail")
	}
	for range 30 {
		add("pass")
	}
	got := trimCheckerRecent(rows, 20)
	fails := 0
	for _, r := range got {
		if r.Status == "fail" {
			fails++
		}
	}
	if len(got) != 20 || fails != 3 || got[len(got)-1].Status != "pass" {
		t.Fatalf("%d rows, %d fails", len(got), fails)
	}
	// Only failures: the oldest go first.
	rows = nil
	for range 25 {
		add("fail")
	}
	if got := trimCheckerRecent(rows, 20); len(got) != 20 {
		t.Fatal(len(got))
	}
}
