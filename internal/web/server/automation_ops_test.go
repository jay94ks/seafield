// SPDX-License-Identifier: Apache-2.0

package server

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"slices"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/web/seal"
	"github.com/jay94ks/seafield/internal/web/sfc"
)

// Any test that does something as the automation account which the list
// does not name ends the run: the registered key would be refused it.
func init() {
	onUnlisted = func(op string) {
		fmt.Fprintf(os.Stderr, "FAIL: the automation account does %q, which automationOperations does not list\n", op)
		os.Exit(1)
	}
}

func TestAutomationOperations(t *testing.T) {
	ops := automationOperations()
	if !access.ValidCredentialOperations(ops) {
		t.Fatalf("a credential cannot hold this list (%d names)", len(ops))
	}
	// what the incident response and the webhooks can do on their own
	for _, a := range incidentActions {
		if a.Build == nil || a.ID == "cd-rollback" || a.ID == "rollback-previous" {
			continue
		}
		if lacksOperation(ops, a.Action) {
			t.Errorf("incident action %s: %s is not listed", a.ID, a.Action)
		}
	}
	for _, op := range []string{sfc.ActionApproveAppCD, sfc.ActionRejectAppCD, sfc.ActionPauseAppCD, "service-call",
		sfc.ActionBeginAppUpload, sfc.ActionPutAppPart, sfc.ActionBeginApp} {
		if lacksOperation(ops, op) {
			t.Errorf("%s is not listed", op)
		}
	}
}

// An operation the registered key leaves out raises one alert that names
// it; it is over once the key lists it.
func TestAutomationDeniedAlert(t *testing.T) {
	f, _ := newFakeFixture(t)
	c := &automationConn{s: f.srv, allowed: []string{"certificates"}}
	c.does("certificates")
	c.does(sfc.ActionRestartTask)
	c.does(sfc.ActionRestartTask)
	all, err := f.store.ListOpsAlerts()
	if err != nil || len(all) != 1 || all[0].Kind != alertAutomationDenied || all[0].Task != sfc.ActionRestartTask || !all[0].Open() {
		t.Fatalf("alerts: %v %v", all, err)
	}
	(&automationConn{s: f.srv}).does(sfc.ActionRestartTask) // a key without a list: everything
}

// GET says how the ordinary key is registered: an existing key without a
// list stays as it is and is said to do everything.
func TestAutomationKeyState(t *testing.T) {
	f, _ := newFakeFixture(t)
	f.srv.opt.Seal, _ = seal.Open(t.TempDir(), bytes.Repeat([]byte{3}, seal.KeySize))
	fakeLogin(t, f, "admin")
	borrowReady(t, f)
	_, out := f.do("GET", "/api/v1/system/automation", nil)
	key, _ := out["key"].(map[string]any)
	if key["registered"] != true || key["unrestricted"] != true || key["systemAdmin"] != true {
		t.Fatalf("key: %v", out)
	}
	if ops, _ := out["operations"].([]any); len(ops) != len(automationOperations()) {
		t.Fatalf("operations: %v", out["operations"])
	}
}

// A plan sfcd checks by name is refused before anything is signed, so the
// plan itself has to raise the alert.
func TestAutomationDeniedPlanRead(t *testing.T) {
	f, _ := newFakeFixture(t)
	c := &automationConn{Conn: planConn{}, s: f.srv, allowed: []string{"certificates"}}
	c.TaskRestartPlan(t.Context(), "t", control.TaskRestartQuery{})
	c.ImageCachePlan(t.Context(), sfc.ImageCacheQuery{})
	all, err := f.store.ListOpsAlerts()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range all {
		got = append(got, a.Task)
	}
	slices.Sort(got)
	want := []string{sfc.ActionPruneNodeImages, sfc.ActionRestartTask}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("alerts for %q, want %q", got, want)
	}
}

type planConn struct{ sfc.Conn }

func (planConn) TaskRestartPlan(context.Context, string, control.TaskRestartQuery) (control.TaskRestartPlan, error) {
	return control.TaskRestartPlan{}, nil
}

func (planConn) ImageCachePlan(context.Context, sfc.ImageCacheQuery) (sfc.ImageCachePlan, error) {
	return sfc.ImageCachePlan{}, nil
}
