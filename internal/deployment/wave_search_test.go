// SPDX-License-Identifier: Apache-2.0

package deployment

import (
	"fmt"
	"maps"
	"math/rand"
	"os"
	"slices"
	"strings"
	"testing"
)

// searchedApp is one random redeploy of an app whose Tasks share node-a.
type searchedApp struct {
	services []searchedService
	ingress  int // index of the routed service, -1 for none
}

type searchedService struct {
	volume, changed, added, secret, fresh bool
	// deps names earlier services by index; true is "completed". The redeploy
	// introduces those of later.
	deps, later map[int]bool
}

func (a searchedApp) String() string {
	var out []string
	for i, s := range a.services {
		out = append(out, fmt.Sprintf("s%d{volume:%v changed:%v added:%v secret:%v new volume:%v deps:%v}", i, s.volume, s.changed, s.added, s.secret, s.fresh, s.deps)+fmt.Sprintf("later%v", s.later))
	}
	return strings.Join(out, " ") + fmt.Sprintf(" ingress:%d", a.ingress)
}

func randomApp(r *rand.Rand) searchedApp {
	a := searchedApp{ingress: -1}
	for i := range 2 + r.Intn(3) {
		s := searchedService{volume: r.Intn(3) == 0, changed: r.Intn(4) != 0, added: r.Intn(7) == 0, secret: r.Intn(5) == 0, fresh: r.Intn(8) == 0, deps: map[int]bool{}, later: map[int]bool{}}
		for j := range i {
			if r.Intn(3) == 0 {
				s.deps[j] = r.Intn(5) == 0
				s.later[j] = r.Intn(2) == 0
			}
		}
		a.services = append(a.services, s)
	}
	if r.Intn(2) == 0 {
		a.ingress = r.Intn(len(a.services))
	}
	return a
}

// compose is the app before (second false) or at its redeploy.
func (a searchedApp) compose(base Compose, second bool) Compose {
	c := base
	c.Services = map[string]ComposeService{"db": base.Services["db"]}
	c.Volumes = maps.Clone(base.Volumes)
	c.Networks = maps.Clone(base.Networks)
	template := base.Services["web"]
	runOnce := map[int]bool{}
	for _, s := range a.services {
		for j, completed := range s.deps {
			runOnce[j] = runOnce[j] || completed
		}
	}
	for i, s := range a.services {
		if s.added && !second {
			continue
		}
		name := fmt.Sprintf("s%d", i)
		service := template
		service.Secrets, service.Sfc.Sources, service.Environment, service.DependsOn, service.Sfc.Readiness = nil, nil, nil, nil, nil
		service.Sfc.Node, service.Sfc.Nodes, service.Sfc.PerNode = "", []string{srvA}, 1
		service.Networks = map[string]Attachment{"app": template.Networks["app"]}
		if second && s.changed {
			service.Image = strings.ReplaceAll(service.Image, strings.Repeat("a", 64), strings.Repeat("b", 64))
		}
		if s.volume {
			volume := base.Volumes["mysql-data"]
			volume.Name, volume.External, volume.Sfc.Node = name+"-data", false, srvA
			c.Volumes[name+"-data"] = volume
			service.Volumes = []Mount{{Type: "volume", Source: name + "-data", Target: "/data"}}
		}
		if second && s.secret {
			service.Secrets, service.Sfc.Sources = template.Secrets, template.Sfc.Sources
		}
		if second && s.fresh {
			volume := base.Volumes["mysql-data"]
			volume.Name, volume.External, volume.Sfc.Node = name+"-more", false, srvA
			c.Volumes[name+"-more"] = volume
			service.Volumes = append(slices.Clone(service.Volumes), Mount{Type: "volume", Source: name + "-more", Target: "/more"})
		}
		if len(s.deps) != 0 {
			service.DependsOn = Dependencies{}
			for j := range s.deps {
				if (a.services[j].added || s.later[j]) && !second {
					continue
				}
				condition := "service_started"
				if runOnce[j] {
					condition = "service_completed_successfully"
				}
				service.DependsOn[fmt.Sprintf("s%d", j)] = ServiceDependency{Condition: condition}
			}
		}
		c.Services[name] = service
	}
	if a.ingress >= 0 && !a.services[a.ingress].added && !runOnce[a.ingress] {
		declaration := &IngressDeclaration{Node: srvA, Host: "app.test", Listeners: []ListenerDeclaration{{Address: "192.0.2.11:8080"}}, Runtime: IngressRuntime{MaxRequests: 2, MaxConnections: 8, MaxHeaderBytes: 4096, MaxBodyBytes: 1 << 20, BufferBytes: 128 << 10, RequestTimeoutMS: 30000, DialTimeoutMS: 1000, ResponseHeaderTimeoutMS: 2000, HealthIntervalMS: 100}}
		declaration.Backend.Service, declaration.Backend.Port, declaration.Backend.HealthPath = fmt.Sprintf("s%d", a.ingress), 8080, "/readyz"
		c.Sfc.Ingress = declaration
	}
	return c
}

// runRollout runs every wave with every step succeeding, to the end of the
// deploy. A rollout that cannot go on and has not ended fails the test.
func runRollout(t *testing.T, x *inventoryFixture) {
	t.Helper()
	for i := 0; i < 64 && x.e.d.Replacement != nil && x.e.d.Replacement.Phase != phaseComplete; i++ {
		if x.e.d.Replacement.Phase == phaseRetiring {
			if x.e.d.Replacement.surgeWave() {
				closeSurgeWave(t, x)
			} else {
				closeReplacementWave(t, x)
			}
			continue
		}
		reportListeners(t, x)
		applyReplacementWave(t, x)
		reportTasks(x)
		reportListeners(t, x)
		next, err := x.a.WithOneShotWave(true).AdvanceReplacement(x.a.Revision(), x.f.c, x.now)
		if err != nil {
			var waiting []string
			for _, step := range x.b.Steps() {
				if stage, _ := x.e.Stage(step.Key); stage.Result == nil {
					waiting = append(waiting, step.Key)
				}
			}
			t.Fatalf("stuck at wave %d in %s: %v; not applied %v", x.e.d.Replacement.Wave, x.e.d.Replacement.Phase, err, waiting)
		}
		x.keep(next, nil)
		x.e, _ = x.a.Execution()
	}
	if x.e.d.Replacement == nil {
		applyReplacementWave(t, x)
		reportTasks(x)
	}
	reportListeners(t, x)
	x.save(x.e.Finish(x.e.Revision(), x.now))
	x.sync()
	if x.e.Status() != "Succeeded" {
		t.Fatal("ended", x.e.Status())
	}
}

// reportTasks reports every applied Task healthy, or exited cleanly when it
// runs once.
func reportTasks(x *inventoryFixture) {
	for _, step := range x.b.Steps() {
		stage, _ := x.e.Stage(step.Key)
		if step.Kind != "task" || stage.Result == nil || stage.Held() {
			continue
		}
		if step.Completion == Completed {
			x.exit(step.Key, 0)
		} else {
			x.observe(step.Key, true, false)
		}
	}
	x.sync()
}

// Every accepted redeploy of a random app can be carried to its end, in each of
// searchModes. The apps come from one seed, so a case number names
// the same app every run. The ordinary run takes searchRun of them in every mode
// and the split modes of searchSplit; SFC_SEARCH_ALL=1 takes all.
func TestEveryRandomRedeployEnds(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	all := os.Getenv("SFC_SEARCH_ALL") != ""
	for n := range searchCases {
		app := randomApp(r)
		for _, mode := range searchModes {
			if !all && n >= searchRun && !(mode.split && slices.Contains(searchSplit, n)) {
				continue
			}
			t.Run(fmt.Sprintf("%d/split=%v,added=%v,images=%v", n, mode.split, mode.added, mode.images), func(t *testing.T) {
				t.Parallel()
				defer func() {
					if t.Failed() {
						t.Log(app)
					}
				}()
				var next Compose
				x := redeployedFixtureBegin(t, func(_ *fixture, input *Compose, _ *PlanningContext) {
					next = app.compose(*input, true)
					*input = app.compose(*input, false)
				}, func(input *Compose) { *input = next }, func(ctx *PlanningContext) {
					ctx.Features[FeatureTaskSurge], ctx.Features[FeatureSurgeNeeds] = true, true
					ctx.Features[FeatureWaveSplit], ctx.Features[FeatureWaveSplitAdded] = mode.split, mode.added
					ctx.Features[FeatureImageFirst] = mode.images
					ctx.Features[FeatureRunOnceEdges] = true
					ctx.Features["test-allow-refusal"] = true
				}, true)
				if x.beginErr != nil {
					t.Skip(x.beginErr)
				}
				runRollout(t, x)
			})
		}
	}
}

const (
	searchCases = 100
	searchRun   = 8
)

// searchModes are app-wave-split (41), app-wave-split-added (45), which only
// divides a plan that 41 may divide, and app-image-first (44).
var searchModes = []struct{ split, added, images bool }{
	{false, false, false}, {true, false, false}, {true, true, false},
	{false, false, true}, {true, false, true}, {true, true, true},
}

// searchSplit are apps whose split plan stops a Task before another surges.
var searchSplit = []int{45, 57, 65, 66, 70, 82, 93, 98}
