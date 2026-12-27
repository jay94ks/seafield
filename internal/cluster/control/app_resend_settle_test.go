// SPDX-License-Identifier: Apache-2.0

package control

import (
	"errors"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// A deploy whose Task command was lost, resent and then refused ends Failed, and
// the next deploy of the app is accepted.
func TestDeployAfterAResentRefusedCommand(t *testing.T) {
	f, app := beginImageReplacement(t, true)
	x := newAppScenario(t, f, app)
	x.cluster = buildinfo.MustFeatures(buildinfo.AppFailedBaseV1, buildinfo.AppDeploymentTakeoverV1)
	x.run()
	x.edit("refused", func(c *deployment.Compose) {
		web := c.Services["web"]
		web.CPUs, web.Memory = "0.2", "50331648"
		c.Services["web"] = web
	})
	x.applyAllowedExcept("task")
	_, _, e := x.view()
	key := ""
	for _, step := range e.Steps() {
		if step.Kind == "task" {
			key = step.Key
			break
		}
	}
	x.report("prepare", key, nil, nil)
	x.report("send", key, nil, nil)
	x.report("unknown", key, nil, nil)
	_, i, e := x.view()
	unknown := e.UnknownSteps()
	if len(unknown) != 1 {
		t.Fatal("not unknown", unknown)
	}
	x.change("resend", "resume-app-step", i.Revision(), AppStepReplay{Tenant: "tenant", App: x.app, Operation: e.ActiveOperation(), Key: key, Command: unknown[0].Command})
	x.report("send", key, nil, nil)
	_, _, e = x.view()
	stage, _ := e.Stage(key)
	s, result, err := state.ApplyTransactional(x.f.s, x.f.s.Index()+1, *stage.Command, func(state.State, state.State, state.Command) error {
		return errors.New("refused")
	}, x.f.p.Reduce, x.f.p.AdmitModule, x.f.p.AdmitAppMutation, x.f.p.AdmitAppPatch)
	if err != nil || result.Code == state.Applied {
		t.Fatal("the task command was not refused", result, err)
	}
	x.f.s = s
	x.reportRefused("collect", key, nil, nil, &result.Code)
	_, _, e = x.view()
	if e.Status() != "Failed" {
		t.Fatal("the deploy did not fail", e.Status())
	}
	x.edit("fixed", func(c *deployment.Compose) {
		web := c.Services["web"]
		web.Image = strings.ReplaceAll(web.Image, strings.Repeat("b", 64), strings.Repeat("c", 64))
		c.Services["web"] = web
	})
}

// A command lost while the app goes down is resent, refused and collected, and
// the down finishes.
func TestDownFinishesAfterAResendOfALostCommand(t *testing.T) {
	x, _ := surgingApp(t, false)
	x.cluster = buildinfo.MustFeatures(buildinfo.AppFailedBaseV1, buildinfo.AppDeploymentTakeoverV1)
	for x.applyAllowedExcept("task") {
	}
	_, _, e := x.view()
	key := ""
	for _, step := range e.Steps() {
		if step.Kind == "task" && e.ReplacementAllows(step.Key) {
			key = step.Key
			break
		}
	}
	x.report("prepare", key, nil, nil)
	x.report("send", key, nil, nil)
	_, _, e = x.view()
	stage, _ := e.Stage(key)
	command := *stage.Command
	x.down("stop")
	x.report("unknown", key, nil, nil)
	_, i, e := x.view()
	unknown := e.UnknownSteps()
	if len(unknown) != 1 {
		t.Fatal("not unknown", unknown)
	}
	x.change("resend", "resume-app-step", i.Revision(), AppStepReplay{Tenant: "tenant", App: x.app, Operation: e.ActiveOperation(), Key: key, Command: unknown[0].Command})
	x.report("send", key, nil, nil)
	answer := x.apply(command)
	if answer.Code == state.Applied {
		t.Fatal("new generation created after the down")
	}
	x.reportRefused("collect", key, nil, nil, &answer.Code)
}
