// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/gatetable"
)

// inputsRun drives one app with an inputs stage through the control FSM and
// records what it did, so a test can assert on a whole sequence: which
// reports became Raft entries (a report applied twice with the same intent is
// a repeated write) and whether the node's verdict on its own view
// (ExplainAppReduce) agreed with the FSM's.
type inputsRun struct {
	t   *testing.T
	f   *backupCoreFixture
	app string

	carry     bool     // reports carry buildinfo.AppInputsCarryV1 (set 19)
	entries   []string // "action key" of every report that became an entry
	disagree  []string // node and FSM verdicts that differ
	refusals  []string // refused reports with the node's reason
	startedAt uint64
}

var (
	inputsRunsMu sync.Mutex
	inputsRuns   = map[*backupCoreFixture]*inputsRun{}
)

func runOf(f *backupCoreFixture) *inputsRun {
	inputsRunsMu.Lock()
	defer inputsRunsMu.Unlock()
	return inputsRuns[f]
}

func (r *inputsRun) record(action, key, explained string, result state.Result, err error) {
	applied := err == nil && result.Code == state.Applied
	if applied {
		r.entries = append(r.entries, action+" "+key)
	} else {
		r.refusals = append(r.refusals, fmt.Sprintf("%s %s code=%v: %s", action, key, result.Code, explained))
	}
	if nodeSaysApplies := strings.HasPrefix(explained, "the report applies"); nodeSaysApplies != applied {
		r.disagree = append(r.disagree, fmt.Sprintf("%s %s: node=%q fsm code=%v", action, key, explained, result.Code))
	}
}

// repeatedWrites names every (action, stage) that became a Raft entry more
// than once, except actions that legitimately repeat per stage generation.
func (r *inputsRun) repeatedWrites() []string {
	seen := map[string]int{}
	var out []string
	for _, e := range r.entries {
		seen[e]++
		if seen[e] == 2 {
			out = append(out, e)
		}
	}
	return out
}

func newInputsRun(t *testing.T, replicas int) *inputsRun {
	t.Helper()
	return newRun(t, replicas, true)
}

// newRun deploys-ready fixture; withSource false leaves the tenant without
// a registry source (no inputs stage until one is added).
func newRun(t *testing.T, replicas int, withSource bool) *inputsRun {
	t.Helper()
	f := managedDNSTaskCoreFixture(t)
	f.protectedRegistryLogin("username", "login", "password")
	if withSource {
		f.registrySource("trust-a", 0, "username")
	}
	r := &inputsRun{t: t, f: f, app: "first"}
	inputsRunsMu.Lock()
	inputsRuns[f] = r
	inputsRunsMu.Unlock()
	t.Cleanup(func() {
		inputsRunsMu.Lock()
		delete(inputsRuns, f)
		inputsRunsMu.Unlock()
	})
	managedDNSTaskCoreBegin(t, f, r.app, "10.80.1.2", "web", func(c *deployment.Compose, _ *deployment.PlanningContext) {
		s := c.Services["web"]
		s.Sfc.Node, s.Sfc.Nodes, s.Sfc.PerNode = "", []string{"node-a"}, uint32(replicas)
		a := s.Networks["lan"]
		a.IPv4 = ""
		s.Networks["lan"] = a
		c.Services["web"] = s
	})
	f.commitAppApprovals(r.app, 2)
	managedDNSTaskCoreSubmit(t, f, r.app, deployment.ResourceKey("network-ref", "tenant", r.app, "lan/node-a"), true, state.Applied)
	applyDNSCoreReport(t, f, managedDNSCoreReport(t, f, f.node), state.Applied)
	return r
}

// feature turns on the reports of one gated feature, the way a node of a
// build that has it stamps them.
func (r *inputsRun) withCarry() *inputsRun { r.carry = true; return r }

func (r *inputsRun) execution() deployment.Execution {
	apps, _ := r.f.p.Apps(r.f.s)
	x, _ := apps.Execution("tenant", r.app)
	return x
}

// deploy runs the original deploy to its finish.
func (r *inputsRun) deploy() {
	r.t.Helper()
	for _, s := range r.execution().Steps() {
		if s.Kind == "network-ref" {
			continue
		}
		if why := driveStage(r.t, r.f, r.app, s.Key, s.Kind); why != "" {
			r.t.Fatal("original deploy:", why)
		}
	}
	if why := bindTasks(r.t, r.f, r.app); why != "" {
		r.t.Fatal("original deploy:", why)
	}
	if why := observeAll(r.t, r.f, r.app); why != "" {
		r.t.Fatal("original deploy:", why)
	}
	managedDNSTaskCoreProgress(r.t, r.f, r.app, "finish", "", nil)
}

// replace accepts a replacement of the app's input and returns its phase.
func (r *inputsRun) replace(mutate func(*deployment.Compose), features ...buildinfo.Feature) string {
	r.t.Helper()
	r.entries, r.refusals = nil, nil // count the replacement's own entries
	f := r.f
	apps, _ := f.p.Apps(f.s)
	e, _ := apps.Execution("tenant", r.app)
	raw, _ := e.Blueprint().Encode()
	var record struct{ Input deployment.Compose }
	if json.Unmarshal(raw, &record) != nil {
		r.t.Fatal("original input")
	}
	mutate(&record.Input)
	catalog, _ := f.p.Catalog(f.s)
	planning, err := f.p.AppPlanning(f.s, "admin", "tenant")
	if err != nil {
		r.t.Fatal(err)
	}
	// The client plans with the features its cluster has.
	planning.Features[deployment.FeatureSurgeInputs] = slices.Contains(features, buildinfo.AppSurgeInputsV1)
	plan, err := deployment.CompileApp(record.Input, catalog, planning)
	if err != nil {
		r.t.Fatal(err)
	}
	raw, err = plan.Encode()
	if err != nil {
		r.t.Fatal(err)
	}
	f.apply("replacement-upload", "begin-app-upload", 0, AppUploadBegin{Tenant: "tenant", App: r.app, Deployment: "deploy", ID: "replacement", Length: len(raw), Digest: sha256.Sum256(raw)}, state.Applied)
	for start, index := 0, 0; start < len(raw); start, index = start+deployment.ArtifactPartBytes, index+1 {
		f.apply(fmt.Sprintf("replacement-part-%d", index), "put-app-part", uint64(index+1), AppUploadPart{Tenant: "tenant", ID: "replacement", Index: index, Data: raw[start:min(len(raw), start+deployment.ArtifactPartBytes)]}, state.Applied)
	}
	apps, _ = f.p.Apps(f.s)
	entry := apps.entry(appKey("tenant", r.app))
	target := entry.beginTarget()
	if inv, ok := apps.Inventory("tenant", r.app); ok {
		if len(features) > 0 {
			inv = inv.WithBoundNeeds(apps.BoundNeeds("tenant", r.app))
		}
		if changes, err := inv.Changes(plan, false); err == nil {
			for _, c := range changes {
				r.t.Log("change", c.Key, c.Action)
			}
		} else {
			r.t.Log("changes error", err)
		}
	}
	f.applyWithFeatures("accept-replacement", "begin-app", entry.Inventory.Revision(), AppBegin{Target: &target, Tenant: "tenant", App: r.app, Deployment: "deploy", Upload: "replacement", Operation: "rolling"}, state.Applied, features...)
	apps, _ = f.p.Apps(f.s)
	i, _ := apps.Inventory("tenant", r.app)
	ix, _ := i.Execution()
	if rep, ok := ix.Replacement(); ok {
		return rep.Phase
	}
	return ""
}

// run drives the open execution to its end and returns the first refusal.
// A replacement releases its steps in waves, so it makes passes: each pass
// does what the wave allows (mutate, bind-inputs, observe) for every step not
// done yet, and ends when nothing moved.
func (r *inputsRun) run() string {
	r.t.Helper()
	done := func(key string) bool {
		s, _ := r.execution().Stage(key)
		return s.Result != nil && s.Observation != nil
	}
	for pass := 0; pass < 8; pass++ {
		moved := false
		for _, s := range r.execution().Steps() {
			if done(s.Key) || !r.execution().ReplacementAllows(s.Key) {
				continue
			}
			before := r.f.s.Index()
			st, _ := r.execution().Stage(s.Key)
			if st.Result == nil {
				if why := driveStage(r.t, r.f, r.app, s.Key, s.Kind); why != "" {
					if strings.Contains(why, "DEPENDENCY_PENDING") || strings.Contains(why, "REPLACEMENT_WAVE_PENDING") {
						continue // a later pass: its dependency is not observed yet
					}
					return why + fmt.Sprint(" waiting=", r.execution().Waiting(10, 10))
				}
			}
			if s.Kind != "task" { // a Task is observed after bind-inputs
				if why := observeStage(r.t, r.f, r.app, s.Key, s.Kind); why != "" {
					return why
				}
			}
			moved = moved || r.f.s.Index() != before
		}
		before := r.f.s.Index()
		if why := bindTasks(r.t, r.f, r.app); why != "" {
			return why
		}
		for _, s := range r.execution().Steps() {
			st, _ := r.execution().Stage(s.Key)
			inputs, _ := r.execution().Stage("workload/inputs/" + strings.TrimPrefix(s.Key, "workload/task/"))
			if s.Kind == "task" && st.Result != nil && st.Observation == nil && inputs.Observation != nil && r.execution().ReplacementAllows(s.Key) {
				if why := observeStage(r.t, r.f, r.app, s.Key, s.Kind); why != "" {
					return why
				}
			}
		}
		moved = moved || r.f.s.Index() != before
		if !moved {
			break
		}
	}
	for _, s := range r.execution().Steps() {
		if !done(s.Key) && r.execution().ReplacementAllows(s.Key) {
			return "stage not finished: " + s.Key + fmt.Sprint(" waiting=", r.execution().Waiting(10, 10))
		}
	}
	return ""
}

// settled checks the book: one live binding per source.
func (r *inputsRun) settled() {
	r.t.Helper()
	apps, _ := r.f.p.Apps(r.f.s)
	if len(apps.sources) != len(apps.bindings.Live()) {
		r.t.Fatal("binding sources and live bindings disagree", len(apps.sources), len(apps.bindings.Live()))
	}
}

func (r *inputsRun) clean() {
	r.t.Helper()
	if len(r.disagree) != 0 {
		r.t.Fatal("the node's verdict and the FSM's differ:", r.disagree)
	}
	if d := r.repeatedWrites(); len(d) != 0 {
		r.t.Fatal("repeated Raft writes for the same report:", d)
	}
}

func newImage(c *deployment.Compose) {
	service := c.Services["web"]
	service.Image = strings.ReplaceAll(service.Image, strings.Repeat("a", 64), strings.Repeat("b", 64))
	c.Services["web"] = service
}

// The stuck hsim-compute sequence, step by step through the FSM: an image
// that comes through an external registry source (so an inputs stage exists)
// moves in a surge while the tenant's trust view changed.
func TestIncident1923_SurgeWithInputsStageUnderChangedTrust(t *testing.T) {
	r := newInputsRun(t, 2)
	r.deploy()
	r.f.registrySource("trust-b", 1, "login")
	if phase := r.replace(newImage); phase != "surging" {
		t.Fatal("not a surge:", phase)
	}
	if why := r.run(); why != "" {
		t.Fatal("replacement:", why, r.refusals)
	}
	r.settled()
	r.clean()
}

// sourceAddedRun deploys without a registry source, adds one, and accepts a
// replacement (the image moves too when imageMoves), with the new inputs
// stage's approvals committed. The entry names the given features.
func sourceAddedRun(t *testing.T, imageMoves bool, features ...buildinfo.Feature) *inputsRun {
	t.Helper()
	r := newRun(t, 2, false)
	r.deploy()
	r.f.registrySource("trust-b", 0, "username")
	r.replace(func(c *deployment.Compose) {
		if imageMoves {
			newImage(c)
		}
	}, features...)
	r.f.commitAppApprovals(r.app, 2)
	return r
}

// A surge replacement whose plan creates an inputs stage (the tenant gained a
// registry source since the last deploy) and moves the image. Old verdict
// (no app-surge-inputs): the new generation of each Task is allowed next to
// its original, but the created inputs stage has no previous generation, so
// it is not a surge target (replacement_surge.go surgeTask) and, with the
// originals live, only stages with a base pass (replacementAllows). The
// inputs stage waits on the wave (REPLACEMENT_WAVE_PENDING), the Task waits
// on its inputs, and the surge never completes. With the feature the created
// inputs stage runs with the wave and the surge completes.
func TestIncident1923_SurgeWithCreatedInputsStage(t *testing.T) {
	inputs := "workload/inputs/tenant/first/web/node-a/r1"
	t.Run("old verdict stalls and says why", func(t *testing.T) {
		r := sourceAddedRun(t, true)
		if rep, ok := r.execution().Replacement(); !ok || rep.Phase != "surging" {
			t.Fatal("not a surge:", rep, ok)
		}
		if why := r.run(); !strings.Contains(why, "stage not finished") {
			t.Fatal("the stall changed:", why)
		}
		if r.execution().ReplacementAllows(inputs) {
			t.Fatal("the created inputs stage is allowed without the feature")
		}
		res, err := tryProgress(t, r.f, r.app, "prepare", inputs)
		if err != nil || res.Code == state.Applied {
			t.Fatal("prepare of the created inputs stage applied", res, err)
		}
		got := r.refusals[len(r.refusals)-1]
		for _, want := range []string{"replacement wave 1 of 1 is surging", inputs, "without app-surge-inputs"} {
			if !strings.Contains(got, want) {
				t.Fatalf("refusal %q does not name %q", got, want)
			}
		}
	})
	t.Run("app-surge-inputs completes", func(t *testing.T) {
		r := sourceAddedRun(t, true, buildinfo.AppSurgeInputsV1)
		if rep, ok := r.execution().Replacement(); !ok || rep.Phase != "surging" {
			t.Fatal("not a surge:", rep, ok)
		}
		if why := r.run(); why != "" {
			t.Fatal("replacement:", why, r.refusals)
		}
		r.settled()
		r.clean()
	})
}

// The trust view gains a registry source after the deploy and the
// replacement is stop-first: both run to the end, with set 20 off or on.
func TestIncident1923_SourceAddedAfterDeploy(t *testing.T) {
	for _, features := range [][]buildinfo.Feature{nil, {buildinfo.AppBindingNeedsV1}} {
		t.Run(fmt.Sprint("features=", len(features)), func(t *testing.T) {
			r := sourceAddedRun(t, false, features...)
			if why := r.run(); why != "" {
				t.Fatal("replacement:", why, r.refusals)
			}
			r.settled()
			r.clean()
		})
	}
}

// A same-generation update of the Task (an alias) with the inputs stage in
// place: the Task moves in place and its binding is carried. Under
// AppInputsCarryV1 (set 19) this runs to its end.
func TestIncident1923_InPlaceTaskUpdateWithCarry(t *testing.T) {
	r := newInputsRun(t, 2).withCarry()
	r.deploy()
	r.replace(addAlias)
	if why := r.run(); why != "" {
		t.Fatal("replacement:", why, r.refusals)
	}
	r.settled()
	r.clean()
}

// The same sequence on a cluster without set 19 keeps the old verdict: the
// book refuses the moved inputs (Invalid) at bind-inputs although the node's
// view says the report applies. This is the old-verdict branch the 0.2
// cleanup keeps until the v1 cleanup build (class B in detours-control.md);
// when the branch goes, this test goes with it.
func TestIncident1923_InPlaceTaskUpdateWithoutCarryKeepsOldVerdict(t *testing.T) {
	r := newInputsRun(t, 2)
	r.deploy()
	r.replace(addAlias)
	why := r.run()
	if !strings.Contains(why, "bind-inputs") || !strings.Contains(why, "code=2") {
		t.Fatal("old verdict changed:", why)
	}
	// The node's replay runs the FSM's validation too: it names the refusal
	// the book gives, so it no longer says the report applies.
	if len(r.disagree) != 0 {
		t.Fatal("the node's replay and the FSM disagree:", r.disagree)
	}
	if !strings.Contains(strings.Join(r.refusals, "\n"), "module step refuses at validate") {
		t.Fatal("the node's replay does not name the module step:", r.refusals)
	}
}

func addAlias(c *deployment.Compose) {
	s := c.Services["web"]
	a := s.Networks["lan"]
	a.Aliases = append(a.Aliases, "web-two")
	s.Networks["lan"] = a
	c.Services["web"] = s
}

// Gate table (incident 1923): the verdict of a replacement run with and
// without app-surge-inputs. Only a surge with a created inputs stage differs;
// everything else keeps its verdict.
func TestGateTableAppSurgeInputs(t *testing.T) {
	verdict := func(why string) string {
		if why == "" {
			return "completes"
		}
		return "stalls"
	}
	gate := func(on bool) []buildinfo.Feature {
		if on {
			return []buildinfo.Feature{buildinfo.AppSurgeInputsV1}
		}
		return nil
	}
	gatetable.Check(t, []gatetable.Case{
		{Name: "surge with a created inputs stage", Off: "stalls", On: "completes", Run: func(t *testing.T, on bool) string {
			return verdict(sourceAddedRun(t, true, gate(on)...).run())
		}},
		gatetable.Same("stop-first with a created inputs stage", "completes", func(t *testing.T, on bool) string {
			return verdict(sourceAddedRun(t, false, gate(on)...).run())
		}),
		gatetable.Same("surge with an existing inputs stage under changed trust", "completes", func(t *testing.T, on bool) string {
			r := newInputsRun(t, 2)
			r.deploy()
			r.f.registrySource("trust-b", 1, "login")
			r.replace(newImage, gate(on)...)
			return verdict(r.run())
		}),
	})
}
