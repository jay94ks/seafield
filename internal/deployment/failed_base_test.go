// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"errors"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
)

const dbTag = "docker.io/library/mysql:8.4"

var dbRunning = "docker.io/library/mysql@sha256:" + strings.Repeat("c", 64)

// refusedEditFixture is an app whose last deploy changed web and failed: its
// command wrote over the running generation and was refused, so web still
// runs what the deploy before it made.
func refusedEditFixture(t *testing.T) (x *inventoryFixture, edit func(mode string) (Blueprint, PlanningContext), web string) {
	t.Helper()
	tag, running := dbTag, dbRunning
	raw := strings.ReplaceAll(composeFixture, "DIGEST", strings.Repeat("a", 64))
	raw = strings.Replace(raw, "docker.io/library/mysql@sha256:"+strings.Repeat("a", 64), tag, 1)
	c, err := ParseCompose([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	x, _ = tagFixtureOf(t, c, "db", tag, running)
	web = ResourceKey("task", "tenant", "php-mysql", "web")
	edit = func(mode string) (Blueprint, PlanningContext) {
		c.Services["web"].Environment["MODE"] = mode
		b, ctx := x.current(c)
		ctx.Features[FeatureTaskSurge] = true
		ctx.Features[FeatureTagReplan] = true
		return b, ctx
	}
	b, ctx := edit("refused")
	x.keep(x.a.BeginDeploy(x.a.Revision(), x.f.c, ctx, b, "refused", "submitter", 1, false))
	_, next, err := x.a.ResolveDeployImages(x.f.c, ctx, []ImageResolution{{Ref: tag, Digest: running}})
	if err != nil || next == nil {
		t.Fatal("fixture: the old entry must drop the waves", err)
	}
	x.e, x.b = *next, b
	x.sync()
	for _, s := range b.Steps() {
		if s.Key == web {
			break
		}
		x.completeStep(s.Key)
	}
	x.prepare(web)
	cmd := x.send(web)
	shared, result, err := state.ApplyChecked(x.shared, x.shared.Index()+1, cmd, func(state.State, state.State, state.Command) error { return errors.New("refused") })
	if err != nil || result.Code == state.Applied {
		t.Fatal("fixture: the write over the running generation must be refused", result, err)
	}
	x.shared = shared
	x.save(x.e.Commit(x.e.Revision(), web, cmd, result))
	x.sync()
	if !x.e.settledFailure() {
		t.Fatal("fixture status", x.e.Status())
	}
	return x, edit, web
}

// The deploy after a failed one replaces the Task the failed one never
// applied: what runs is an earlier deploy's, and its claim says so. It runs to
// Succeeded, held for its tags or not.
func TestDeployAfterAFailedOneReplacesWhatItNeverApplied(t *testing.T) {
	for name, held := range map[string]bool{"held for its tags": true, "not held": false} {
		t.Run(name, func(t *testing.T) {
			x, edit, web := refusedEditFixture(t)
			original := x.a.d.Claims[x.a.claim(web)]
			b, ctx := edit("fixed")
			ctx.Features[FeatureTagReplan] = held
			ctx.Features[FeatureTagHoldPlan], ctx.Features[FeatureFailedBase] = true, true
			x.keep(x.a.BeginDeploy(x.a.Revision(), x.f.c, ctx, b, "fixed", "submitter", 1, false))
			x.e, _ = x.a.Execution()
			x.b = b
			if x.e.TagHeld() != held {
				t.Fatal("held", x.e.TagHeld())
			}
			images := []ImageResolution{{Ref: dbTag, Digest: dbRunning}}
			if held {
				n, next, err := x.a.ResolveDeployImages(x.f.c, ctx, images)
				if err != nil || next != nil {
					t.Fatal("the held deploy was not planned again", err)
				}
				x.keep(n, nil)
				x.e, _ = x.a.Execution()
			} else {
				x.save(x.e.ResolveImages(x.e.Revision(), images))
				x.sync()
			}
			if p, replacing := x.e.Replacement(); !replacing || p.Waves != 1 || p.Phase != phaseRetiring || !x.e.d.Replacement.ClaimSource {
				t.Fatalf("replacement %v %+v", replacing, p)
			}
			stage, _ := x.e.Stage(web)
			if !stage.Held() || stage.Previous.Command != original.Command || stage.Previous.Result != original.Result {
				t.Fatal("the running original is not the one its claim records")
			}
			closeReplacementWave(t, x)
			applyReplacementWave(t, x)
			if s, _ := x.e.Stage(web); s.Result == nil || s.Result.Generation <= original.Result.Generation {
				t.Fatal("no new generation in the original's place")
			}
			x.keep(x.a.AdvanceReplacement(x.a.Revision(), x.f.c, x.now))
			x.e, _ = x.a.Execution()
			x.save(x.e.Finish(x.e.Revision(), x.now))
			x.sync()
			if x.e.Status() != "Succeeded" || x.e.ActiveOperation() != "fixed" {
				t.Fatal("the deploy did not finish", x.e.Status())
			}
		})
	}
}

// Entries before the feature keep their refusal.
func TestDeployAfterAFailedOneWithoutTheFeatureIsRefused(t *testing.T) {
	x, edit, _ := refusedEditFixture(t)
	b, ctx := edit("fixed")
	ctx.Features[FeatureTagReplan] = false
	n, err := x.a.BeginDeploy(x.a.Revision(), x.f.c, ctx, b, "fixed", "submitter", 1, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := n.ValidateRefusal(); got != "EXECUTION_REPLACEMENT" {
		t.Fatalf("refusal %q", got)
	}
}
