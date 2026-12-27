// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"errors"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// refuseTask sends the active deploy's first Task command and has every
// server refuse it: the deploy ends Failed with the Task running what the
// deploy before it applied.
func (x *appScenario) refuseTask() string {
	x.t.Helper()
	x.applyAllowedExcept("task")
	_, _, e := x.view()
	for _, step := range e.Steps() {
		if step.Kind != "task" {
			continue
		}
		x.report("prepare", step.Key, nil, nil)
		x.report("send", step.Key, nil, nil)
		_, _, e = x.view()
		stage, _ := e.Stage(step.Key)
		s, result, err := state.ApplyTransactional(x.f.s, x.f.s.Index()+1, *stage.Command, func(state.State, state.State, state.Command) error {
			return errors.New("refused")
		}, x.f.p.Reduce, x.f.p.AdmitModule, x.f.p.AdmitAppMutation, x.f.p.AdmitAppPatch)
		if err != nil || result.Code == state.Applied {
			x.t.Fatal("the task command was not refused", result, err)
		}
		x.f.s = s
		x.reportRefused("collect", step.Key, nil, nil, &result.Code)
		return step.Key
	}
	x.t.Fatal("no task step")
	return ""
}

// A deploy after a failed one replaces the Tasks the failed one never applied,
// side by side, with the owner's start permits given on the way.
func TestDeployAfterARefusedTaskReplacesTheOriginals(t *testing.T) {
	f, app := beginImageReplacement(t, true)
	x := newAppScenario(t, f, app)
	x.cluster = buildinfo.MustFeatures(buildinfo.AppFailedBaseV1)
	x.run()
	x.edit("refused", func(c *deployment.Compose) {
		web := c.Services["web"]
		web.CPUs, web.Memory = "0.2", "50331648"
		c.Services["web"] = web
	})
	key := x.refuseTask()
	_, i, e := x.view()
	if _, replacing := e.Replacement(); replacing || e.Status() != "Failed" {
		t.Fatal("fixture: the update in place must have failed", replacing, e.Status())
	}
	var before deployment.Claim
	for _, claim := range i.Claims() {
		if claim.Step.Key == key {
			before = claim
		}
	}
	x.edit("fixed", func(c *deployment.Compose) {
		web := c.Services["web"]
		web.Image = strings.ReplaceAll(web.Image, strings.Repeat("b", 64), strings.Repeat("c", 64))
		c.Services["web"] = web
	})
	_, _, e = x.view()
	stage, _ := e.Stage(key)
	if p, replacing := e.Replacement(); !replacing || p.Phase != "surging" || !stage.Held() || stage.Previous.Result != before.Result {
		t.Fatalf("the running original is not replaced side by side: %v %+v", replacing, p)
	}
	// The running original keeps its inputs while the new one is not sent.
	a, _, _ := x.view()
	ref := deployment.ObjectRef{Key: key, Generation: before.Result.Generation, Revision: before.Result.Revision}
	b, ok := a.Binding(ref)
	if !ok {
		t.Fatal("the running original lost its binding")
	}
	if _, err := x.f.p.AppBindingPermit(x.f.s, [32]byte(x.key().Public().(ed25519.PublicKey)), AppBindingRequest{Task: ref, Digest: b.Digest(), At: int64(x.at)}); err != nil {
		t.Fatal("the running original lost its permit", err)
	}
	// The new generations start and serve, and only then the originals stop.
	// Closing their addresses needs the DNS consumers' receipts, which this
	// reducer-only scenario does not fake (TestAppScenarioLiveEdits).
	for x.applyAllowed() {
	}
	if _, i, e = x.view(); !i.ReplacementReady(x.at) {
		t.Fatal("the new generations do not take over", e.Status())
	}
	x.report("advance-wave", "", nil, nil)
	_, i, _ = x.view()
	retirement, retiring := i.Retirement()
	if !retiring || len(retirement.Targets) == 0 || !retirement.Targets[0].Superseded {
		t.Fatalf("the originals are not stopped after the new generations served: %+v", retirement)
	}
}

// An owner that restarted between sending a command and hearing the answer
// leaves the stage unknown. It sends the same command once more by itself (or
// the operator does with "app resend"), and the deploy ends from that answer:
// the code of a refusal, or the object the first send wrote.
func TestResendEndsAStageWhoseAnswerWasLost(t *testing.T) {
	for _, run := range []struct{ applied, operator bool }{{applied: true}, {}, {operator: true}} {
		applied := run.applied
		f, app := beginImageReplacement(t, true)
		x := newAppScenario(t, f, app)
		x.cluster = buildinfo.MustFeatures(buildinfo.AppFailedBaseV1)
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
		_, _, e = x.view()
		stage, _ := e.Stage(key)
		original := *stage.Command
		send := func(refuse bool) state.Result {
			validate := func(state.State, state.State, state.Command) error {
				if refuse {
					return errors.New("refused")
				}
				return nil
			}
			s, result, err := state.ApplyTransactional(x.f.s, x.f.s.Index()+1, original, validate, x.f.p.Reduce, x.f.p.AdmitModule, x.f.p.AdmitAppMutation, x.f.p.AdmitAppPatch)
			if err != nil {
				t.Fatal(err)
			}
			x.f.s = s
			return result
		}
		first := send(!applied)
		if (first.Code == state.Applied) != applied {
			t.Fatal("fixture: first send", first)
		}
		// The new owner process knows no answer. An applied command is
		// there to read; a refused one left nothing.
		if applied {
			x.report("collect", key, nil, nil)
		} else {
			x.report("unknown", key, nil, nil)
			_, i, e := x.view()
			unknown := e.UnknownSteps()
			if len(unknown) != 1 || unknown[0].Key != key {
				t.Fatal("not unknown", unknown)
			}
			if run.operator {
				x.f.apply("resend", "resume-app-step", i.Revision(), AppStepReplay{Tenant: "tenant", App: x.app, Operation: e.ActiveOperation(), Key: key, Command: unknown[0].Command}, state.Applied)
			} else {
				x.report("replay", key, nil, nil)
			}
			x.report("send", key, nil, nil)
			again := send(true)
			if again.Code == state.Applied {
				t.Fatal("fixture: second send", again)
			}
			x.reportRefused("collect", key, nil, nil, &again.Code)
		}
		_, _, e = x.view()
		stage, _ = e.Stage(key)
		if stage.Result == nil || (stage.Result.Code == state.Applied) != applied {
			t.Fatal("the stage did not end", applied, stage.Result, e.Status())
		}
		if !applied {
			if e.Status() != "Failed" {
				t.Fatal("the deploy did not fail", e.Status())
			}
			x.edit("fixed", func(c *deployment.Compose) {
				web := c.Services["web"]
				web.Image = strings.ReplaceAll(web.Image, strings.Repeat("b", 64), strings.Repeat("c", 64))
				c.Services["web"] = web
			})
			for x.applyAllowed() {
			}
			if _, i, e := x.view(); !i.ReplacementReady(x.at) {
				t.Fatal("the next deploy does not go on", e.Status())
			}
		}
	}
}
