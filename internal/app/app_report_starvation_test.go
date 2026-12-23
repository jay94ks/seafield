// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"crypto/ed25519"
	"slices"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/identity"
	"github.com/jay94ks/seafield/internal/workload"
)

// A task with a container healthcheck whose verdict does not change is not
// reported again on every pass, although each check has a new time.
func TestHealthcheckedTaskStaysFresh(t *testing.T) {
	key := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
	id := &identity.Identity{Private: key, Public: [32]byte(key.Public().(ed25519.PublicKey))}
	r := &Runtime{Identity: id, controlPolicy: control.Policy{Cluster: [32]byte{1}}}
	now := uint64(time.Now().Unix())
	for _, facts := range []bool{true, false} {
		app := control.AppView{Facts: facts, Operation: deployment.OperationSummary{ID: "operation", Plan: [32]byte{2}}}
		stage := deployment.StageRecord{Key: "workload/task/tenant/app/web", Command: &state.Command{}, Result: &state.Result{Generation: 3, Revision: 7}}
		status := workload.ContainerStatus{NativeID: "original", Running: true, Ready: true, TaskFact: &containerops.TaskFact{State: "running", LastCheck: &containerops.TaskCheck{Checker: "docker-health", Status: "pass", At: now - 5}}}
		o, err := r.appTaskObservation(app, stage, status)
		if err != nil {
			t.Fatal(err)
		}
		if status.TaskFact.LastCheck.At != now-5 {
			t.Fatal("the report changed the measured fact")
		}
		stage.Observation = &o
		if !r.freshAppTaskObservation(stage, status) {
			t.Fatal("a report just made does not count as fresh, facts:", facts)
		}
		if facts {
			status.TaskFact.LastCheck.At = now - 1
			if !r.freshAppTaskObservation(stage, status) {
				t.Fatal("a later check with the same verdict asks for a new report")
			}
		}
		status.TaskFact.LastCheck.Status = "fail"
		if r.freshAppTaskObservation(stage, status) {
			t.Fatal("a changed verdict was not reported")
		}
	}
}

// The same holds for app checks, whose validity moves with every check.
func TestAppCheckedTaskStaysFresh(t *testing.T) {
	at := time.Now()
	stage := deployment.StageRecord{Observation: &deployment.Observation{Native: "original", Applied: true, Healthy: true, Facts: true, At: uint64(at.Unix()), AppChecks: &deployment.AppCheckResult{Status: "pass"}}}
	status := workload.ContainerStatus{NativeID: "original", Running: true, Ready: true}
	gate := deployment.AppCheckResult{Status: "pass", ValidUntil: at.Add(time.Minute).UnixMilli()}
	if !(&Runtime{}).freshAppTaskObservation(stage, status, &gate) {
		t.Fatal("an unchanged app check asks for a new report")
	}
	gate.ValidUntil = at.Add(-time.Minute).UnixMilli()
	if (&Runtime{}).freshAppTaskObservation(stage, status, &gate) {
		t.Fatal("a lapsed app check was not reported")
	}
}

// Renewals of earlier stages do not keep a later stage from being looked at in
// the same pass; a committed report ends the pass.
func TestRenewalsDoNotEndTheWorkloadPass(t *testing.T) {
	var works []appWorkload
	for _, key := range []string{"a", "b", "c", "exited"} {
		works = append(works, appWorkload{step: deployment.Step{Key: key}})
	}
	for _, x := range []struct {
		commits string
		want    []string
	}{{"", []string{"a", "b", "c", "exited"}}, {"b", []string{"a", "b"}}} {
		var seen []string
		progressed, err := (&Runtime{}).walkAppWorkloads(context.Background(), works, func(w appWorkload) (bool, error) {
			seen = append(seen, w.step.Key)
			return w.step.Key == x.commits, nil
		})
		if err != nil || progressed != (x.commits != "") || !slices.Equal(seen, x.want) {
			t.Fatal(seen, progressed, err)
		}
	}
}

// A renewed stage goes behind the ones reported before the renewal.
func TestWorkloadOrderCountsRenewals(t *testing.T) {
	stage := func(key string, at uint64) appWorkload {
		return appWorkload{step: deployment.Step{Key: key}, stage: deployment.StageRecord{Observation: &deployment.Observation{Key: key, Sequence: 1, Applied: true, At: at}}}
	}
	r := &Runtime{renewSent: map[string]observationRenewal{"old": {base: 1, at: 300}}}
	works := []appWorkload{stage("old", 10), stage("new", 200)}
	orderAppWorkloads(works, r.renewedAt)
	if works[0].step.Key != "new" {
		t.Fatal("a renewed stage stays ahead of one that was never renewed")
	}
}
