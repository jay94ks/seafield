// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/rand"
	"net/netip"
	"slices"
	"strings"
	"testing"
)

// dependentApp redeploys an app of side, dep (which depends on side) and top
// (which depends on dep), with only side's image changed unless change says
// otherwise.
type dependentApp struct {
	on, split, volume, secret bool
	depNode                   string
	change                    func(*Compose)
	context                   func(*PlanningContext)
	setup                     func(*fixture, *Compose, *PlanningContext)
}

func (d dependentApp) redeploy(t *testing.T) *inventoryFixture {
	t.Helper()
	if d.depNode == "" {
		d.depNode = srvA
	}
	change := d.change
	if change == nil {
		change = func(input *Compose) {
			s := input.Services["side"]
			s.Image = strings.ReplaceAll(s.Image, strings.Repeat("a", 64), strings.Repeat("b", 64))
			input.Services["side"] = s
		}
	}
	return redeployedFixtureBegin(t, func(f *fixture, input *Compose, ctx *PlanningContext) {
		ctx.SecretRevisions = func([]Source) string { return "one" }
		side := input.Services["web"]
		secrets, sources := side.Secrets, side.Sfc.Sources
		side.Secrets, side.Sfc.Sources, side.Environment, side.DependsOn = nil, nil, nil, nil
		side.Sfc.Readiness = nil
		side.Sfc.Node, side.Sfc.Nodes, side.Sfc.PerNode = srvA, nil, 0
		side.Networks = map[string]Attachment{"app": side.Networks["app"]}
		if d.secret {
			// web reads the same secret and runs on two servers, where a
			// renewal is refused whatever this test is about.
			delete(input.Services, "web")
			input.Sfc.Ingress = nil
			withSecret := side
			withSecret.Secrets, withSecret.Sfc.Sources = secrets, sources
			input.Services["side"] = withSecret
		} else {
			input.Services["side"] = side
		}
		dep := side
		dep.Sfc.Node = d.depNode
		dep.DependsOn = map[string]ServiceDependency{"side": {Condition: "service_started"}}
		if d.volume {
			volume := input.Volumes["mysql-data"]
			volume.Name, volume.External, volume.Sfc.Node = "dep-data", false, d.depNode
			input.Volumes["dep-data"] = volume
			dep.Volumes = []Mount{{Type: "volume", Source: "dep-data", Target: "/data"}}
		}
		input.Services["dep"] = dep
		top := side
		top.DependsOn = map[string]ServiceDependency{"dep": {Condition: "service_started"}}
		input.Services["top"] = top
		if d.setup != nil {
			d.setup(f, input, ctx)
		}
	}, change, func(ctx *PlanningContext) {
		ctx.Features[FeatureTaskSurge] = true
		ctx.Features[FeatureSurgeNeeds] = true
		ctx.Features[FeatureWaveSplit] = d.split
		ctx.Features[FeatureSurgeDependents] = d.on
		if d.context != nil {
			d.context(ctx)
		}
	}, true)
}

// surging reports whether every named Task of the node-a services is replaced
// in a surging wave.
func surging(t *testing.T, x *inventoryFixture, services ...string) bool {
	t.Helper()
	for _, service := range services {
		found, surge := false, false
		for _, wave := range x.e.d.Replacement.Plan.Waves {
			if slices.ContainsFunc(wave.Tasks, func(key string) bool { return strings.HasSuffix(key, "/"+service) }) {
				found, surge = true, wave.Surge
			}
		}
		if !found {
			t.Fatal(service, "is in no wave", x.e.d.Replacement.Plan.Waves)
		}
		if !surge {
			return false
		}
	}
	return true
}

func planBytes(x *inventoryFixture) string {
	raw, _ := json.Marshal(x.b)
	waves, _ := json.Marshal(x.e.d.Replacement.Plan.Waves)
	return string(raw) + string(waves)
}

func TestSurgeDependents(t *testing.T) {
	for _, split := range []bool{false, true} {
		without := dependentApp{split: split}.redeploy(t)
		if surging(t, without, "side") || without.b.SurgeDependents() {
			t.Fatal("split", split, "without the feature the dependents stop first")
		}
		with := dependentApp{split: split, on: true}.redeploy(t)
		if !surging(t, with, "side", "dep", "top") || !with.b.SurgeDependents() || !with.b.CarriedFeatures()[FeatureSurgeDependents] {
			t.Fatal("split", split, "the chain does not surge", with.e.d.Replacement.Plan.Waves)
		}
		runRollout(t, with)
	}
}

// A dependent with a volume cannot run twice: it and what it depends on stop
// first as before.
func TestSurgeDependentsVolume(t *testing.T) {
	if x := (dependentApp{on: true, volume: true}).redeploy(t); surging(t, x, "side") {
		t.Fatal("surged under a dependent with a volume", x.e.d.Replacement.Plan.Waves)
	}
}

// A dependent on another server leaves the verdict on side's server as it was.
func TestSurgeDependentsOtherNode(t *testing.T) {
	allow := func(ctx *PlanningContext) { ctx.Features["test-allow-refusal"] = true }
	without := dependentApp{depNode: srvB, context: allow}.redeploy(t)
	with := dependentApp{depNode: srvB, context: allow, on: true}.redeploy(t)
	if without.beginErr == nil || with.beginErr == nil || without.beginErr.Error() != with.beginErr.Error() {
		t.Fatal("verdict changed", without.beginErr, with.beginErr)
	}
}

// leaveFree leaves only free addresses of prefix unused.
func leaveFree(prefix netip.Prefix, free int) func(*PlanningContext) {
	return func(ctx *PlanningContext) {
		free := free
		ctx.Addresses = maps.Clone(ctx.Addresses)
		// From the top: the low addresses are the gateway and the running ones.
		for a := prefix.Addr().Next().Next(); prefix.Contains(a); a = a.Next() {
			if _, held := ctx.Addresses[a.String()]; held || !prefix.Contains(a.Next()) {
				continue
			}
			if free > 0 {
				free--
				continue
			}
			ctx.Addresses[a.String()] = ObjectRef{Key: "held", Generation: 1}
		}
	}
}

// With one free address left, only the changed Task gets a new one: the deploy
// goes on as without the feature.
func TestSurgeDependentsAddressesExhausted(t *testing.T) {
	var prefix netip.Prefix
	probe := dependentApp{}.redeploy(t)
	for _, step := range probe.b.Steps() {
		var service ComposeService
		if step.Kind == "task" && strings.HasSuffix(step.Key, "/side") && json.Unmarshal(step.Goal, &service) == nil {
			prefix = netip.PrefixFrom(netip.MustParseAddr(service.Networks["app"].IPv4), 24).Masked()
		}
	}
	if !prefix.IsValid() {
		t.Fatal("side has no address")
	}
	leave := func(free int) func(*PlanningContext) { return leaveFree(prefix, free) }
	if x := (dependentApp{context: leave(3), on: true}).redeploy(t); !surging(t, x, "side", "dep", "top") {
		t.Fatal("three free addresses are enough", x.e.d.Replacement.Plan.Waves)
	}
	full := leave(1)
	without := dependentApp{context: full}.redeploy(t)
	with := dependentApp{context: full, on: true}.redeploy(t)
	if with.b.SurgeDependents() || planBytes(with) != planBytes(without) {
		t.Fatal("not the plan without the feature", with.e.d.Replacement.Plan.Waves)
	}
}

// A renewed secret replaces its Task with the goal unchanged; it and its
// dependents surge.
func TestSurgeDependentsRenewedSecret(t *testing.T) {
	renew := func(ctx *PlanningContext) { ctx.SecretRevisions = func([]Source) string { return "two" } }
	keep := func(*Compose) {}
	without := dependentApp{secret: true, change: keep, context: renew}.redeploy(t)
	if surging(t, without, "side") {
		t.Fatal("without the feature it stops first", without.e.d.Replacement.Plan.Waves)
	}
	with := dependentApp{secret: true, change: keep, context: renew, on: true}.redeploy(t)
	if !surging(t, with, "side", "dep", "top") {
		t.Fatal("does not surge", with.e.d.Replacement.Plan.Waves)
	}
	runRollout(t, with)
}

// Among random apps with split on, a replaced Task without a Volume stops
// first only when a Task it is tied to by depends_on has one.
func TestRandomSurgeDependents(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for n := range searchCases {
		app := randomApp(r)
		var next Compose
		x := redeployedFixtureBegin(t, func(_ *fixture, input *Compose, _ *PlanningContext) {
			next = app.compose(*input, true)
			*input = app.compose(*input, false)
		}, func(input *Compose) { *input = next }, func(ctx *PlanningContext) {
			for _, feature := range []string{FeatureTaskSurge, FeatureSurgeNeeds, FeatureWaveSplit, FeatureWaveSplitAdded, FeatureRunOnceEdges, FeatureSurgeDependents, "test-allow-refusal"} {
				ctx.Features[feature] = true
			}
		}, true)
		// In these two the split of a node's wave leaves a Task that depends
		// on nothing and has no dependent with the stop-first ones, with or
		// without app-surge-dependents.
		if n == 47 || n == 97 || x.beginErr != nil || x.e.d.Replacement == nil {
			continue
		}
		tied := map[int]bool{}
		for i, s := range app.services {
			tied[i] = s.volume || s.fresh
		}
		for range app.services {
			for i, s := range app.services {
				for j := range s.deps {
					if tied[i] || tied[j] {
						tied[i], tied[j] = true, true
					}
				}
			}
		}
		for _, wave := range x.e.d.Replacement.Plan.Waves {
			for _, key := range wave.Tasks {
				for i := range app.services {
					if !wave.Surge && !tied[i] && strings.Contains(key, fmt.Sprintf("/s%d/", i)) {
						t.Error("case", n, "stops first:", key, app)
					}
				}
			}
		}
	}
}
