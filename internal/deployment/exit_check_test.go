// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"errors"
	"testing"

	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
	contract "github.com/jay94ks/seafield/lifecycle/v1"
)

func TestExitCheckNeedsItsFeature(t *testing.T) {
	f, c, ctx, _ := lifecyclePlanFixture(t)
	for name, service := range c.Services {
		if service.Sfc.Lifecycle == nil {
			continue
		}
		service.Sfc.Lifecycle.Checks = append(service.Sfc.Lifecycle.Checks, LifecycleCheck{ID: "after", Phase: contract.Exit,
			LifecycleTemplate: LifecycleTemplate{Script: "inline"},
			Actions:           &checker.ActionPolicy{OnReady: checker.RestartContainer, OnWait: checker.RetryContainer, OnStop: checker.KeepContainer}})
		c.Services[name] = service
		break
	}
	_, err := CompileApp(c, f.c, ctx)
	var input *InputError
	if !errors.As(err, &input) || input.Code != "FEATURE_UNAVAILABLE" || input.Path != FeatureExitCheck {
		t.Fatal(err)
	}
	ctx.Features[FeatureExitCheck] = true
	b, err := CompileApp(c, f.c, ctx)
	if err != nil {
		t.Fatal(err)
	}
	madeAgain(t, f, c, ctx, b, FeatureExitCheck)
}

// A replan outside the begin-app entry (CD, held tags) takes the features of
// the running plan from CarriedFeatures.
func madeAgain(t *testing.T, f *fixture, c Compose, ctx PlanningContext, b Blueprint, feature string) {
	t.Helper()
	delete(ctx.Features, feature)
	for name, on := range b.CarriedFeatures() {
		ctx.Features[name] = on
	}
	if _, err := CompileApp(c, f.c, ctx); err != nil {
		t.Fatal(feature, err)
	}
}
