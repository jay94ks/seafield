// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"gopkg.in/yaml.v3"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/network/services"
	"github.com/jay94ks/seafield/internal/schema"
)

// appScenario drives one app through the real reducer and validators the
// way the runtime does on the lab: stage reports, the step mutations they
// dispatch, owner observations, original closure, wave advance and finish.
// Every command is recorded so the run can be replayed on the starting
// snapshot and compared, which is the restart check a node does.
type appScenario struct {
	t        *testing.T
	f        *backupCoreFixture
	app      string
	at       uint64
	start    []byte
	commands []state.Command
	release  *AppBindingRelease
	// node is the server whose runtime reports and signs (the app's owner);
	// the fixture's node when nil.
	node ed25519.PrivateKey
	// lateReport: every new generation reports once more before each
	// retire-finish, which names app-surge-late-report.
	lateReport bool
	// cluster is what the members announce: user changes name the features
	// sfcd would name for them.
	cluster buildinfo.Features
	// features are what the user's entries name besides their own.
	features []buildinfo.Feature
}

func (x *appScenario) key() ed25519.PrivateKey {
	if x.node != nil {
		return x.node
	}
	return x.f.node
}

func newAppScenario(t *testing.T, f *backupCoreFixture, app string) *appScenario {
	t.Helper()
	start, err := state.Encode(f.s)
	if err != nil {
		t.Fatal(err)
	}
	return &appScenario{t: t, f: f, app: app, at: 11, start: start}
}

func (x *appScenario) view() (Apps, deployment.Inventory, deployment.Execution) {
	x.t.Helper()
	a, err := x.f.p.Apps(x.f.s)
	if err != nil {
		x.t.Fatal(err)
	}
	i, _ := a.Inventory("tenant", x.app)
	e, _ := i.Execution()
	return a, i, e
}

func (x *appScenario) apply(cmd state.Command) state.Result {
	x.t.Helper()
	var result state.Result
	var err error
	var verr error
	x.f.s, result, err = state.ApplyTransactional(x.f.s, x.f.s.Index()+1, cmd, func(b, a state.State, c state.Command) error {
		var stage string
		stage, verr = x.f.p.ValidateManagedStage(b, a, c)
		if verr != nil {
			x.t.Log("validator refused at", stage, verr)
		}
		return verr
	}, x.f.p.Reduce, x.f.p.AdmitModule, x.f.p.AdmitAppMutation, x.f.p.AdmitAppPatch)
	if err != nil {
		x.t.Fatal(err)
	}
	x.commands = append(x.commands, cmd)
	return result
}

func (x *appScenario) report(action, key string, retire *AppRetirementProgress, observation *deployment.Observation) {
	x.t.Helper()
	_, i, e := x.view()
	operation := e.ActiveOperation()
	if r, ok := i.Retirement(); ok && strings.HasPrefix(action, "retire-") {
		operation = r.ID
	}
	r := AppProgress{Schema: 1, Cluster: x.f.p.Cluster, Reporter: [32]byte(x.key().Public().(ed25519.PublicKey)), Tenant: "tenant", App: x.app, Operation: operation, Action: action, Key: key, Expected: i.Revision(), RootRevision: x.f.s.Object(AppsKey).Revision, Epoch: x.f.s.ModuleEpoch(), At: x.at, RequestID: fmt.Sprintf("scenario-%d", x.f.s.Index()), Retire: retire, Observation: observation, Release: x.release, LateReport: action == "retire-finish" && x.lateReport, AbandonedFence: retire != nil && retire.Phase == "abandon" && slices.Contains(x.features, buildinfo.AppAbandonedFenceV1)}
	if StageReport(r.Action) {
		r.Stage = x.f.p.StageDigest(x.f.s, r.Tenant, r.App, r.Key)
	}
	r.Signature = ed25519.Sign(x.key(), AppProgressBytes(r))
	cmd, err := r.Command()
	if err != nil {
		x.t.Fatal(err)
	}
	why := ""
	switch action {
	case "prepare", "send":
		why = x.f.p.ExplainAppStageStep(x.f.s, r)
	case "observe":
		why = x.f.p.ExplainAppObserve(x.f.s, r)
	case "finish":
		why = x.f.p.ExplainAppFinish(x.f.s, r)
	case "retire-addresses":
		why = x.f.p.ExplainAddressRetirement(x.f.s, r)
	}
	if result := x.apply(cmd); result.Code != state.Applied {
		x.t.Fatalf("%s %s refused: %v (%s)", action, key, result, why)
	}
}

// closeOriginals runs the owner side of a stop-first closure: drain, the
// signed Gone, proof, delete and address release, then retire-finish.
func (x *appScenario) closeOriginals() {
	x.t.Helper()
	_, i, _ := x.view()
	retirement, ok := i.Retirement()
	if !ok {
		return
	}
	for _, target := range retirement.Targets {
		if target.Closed {
			continue
		}
		key := target.Original.Step.Key
		x.releaseBinding(target.Original)
		if target.Superseded {
			// A surged original stops on its owner's Gone alone.
			value, ok := i.SupersededDrain(key)
			if !ok {
				x.t.Fatal("no superseded drain value", key)
			}
			gone := ed25519.Sign(x.key(), schema.GoneBytes(x.f.p.Cluster, key, target.Original.Result.Generation, value))
			x.report("retire-gone", key, &AppRetirementProgress{Gone: gone}, nil)
			x.releaseAddresses(key, target.Original.Native)
			continue
		}
		phase := func(name string) {
			x.t.Helper()
			x.report("retire-send", key, &AppRetirementProgress{Phase: name}, nil)
			_, i, _ := x.view()
			m, ok := i.Removal(key, name)
			if !ok {
				x.t.Fatal("original removal absent", key, name)
			}
			if result := x.apply(m.Command); result.Code != state.Applied {
				x.t.Fatal("original closure mutation", key, name, result)
			}
			x.report("retire-collect", key, &AppRetirementProgress{Phase: name}, nil)
		}
		phase("drain")
		_, i, _ := x.view()
		drain, _ := i.Removal(key, "drain")
		gone := ed25519.Sign(x.key(), schema.GoneBytes(x.f.p.Cluster, key, target.Original.Result.Generation, []byte(drain.Command.Value)))
		x.report("retire-gone", key, &AppRetirementProgress{Gone: gone}, nil)
		phase("proof")
		phase("delete")
		x.releaseAddresses(key, target.Original.Native)
	}
	if x.lateReport {
		x.reportAgain()
	}
	x.report("retire-finish", "", &AppRetirementProgress{}, nil)
	x.projectDNS()
}

// reportAgain reports every running Task's current generation once more.
func (x *appScenario) reportAgain() {
	x.t.Helper()
	_, _, e := x.view()
	for _, step := range e.Steps() {
		_, _, e = x.view()
		stage, _ := e.Stage(step.Key)
		if step.Kind != "task" || stage.Held() || stage.Result == nil || stage.Observation == nil {
			continue
		}
		o := *stage.Observation
		o.Sequence++
		o.Signature = ed25519.Sign(x.key(), deployment.ObservationBytes(o))
		x.report("observe", step.Key, nil, &o)
	}
}

// projectDNS applies the managed DNS owner's pending projection updates.
func (x *appScenario) projectDNS() {
	x.t.Helper()
	updates, err := x.f.p.ManagedDNSUpdates(x.f.s, [32]byte(x.key().Public().(ed25519.PublicKey)), false)
	if err != nil {
		x.t.Fatal(err)
	}
	for _, update := range updates {
		update.Signature = ed25519.Sign(x.key(), NetworkDNSProgressBytes(update))
		x.commands = append(x.commands, applyDNSCoreReport(x.t, x.f, update, state.Applied))
	}
}

// releaseBinding releases a stopped original's input binding, as its
// owner does before the original's Gone.
func (x *appScenario) releaseBinding(original deployment.Claim) {
	x.t.Helper()
	a, _, _ := x.view()
	ref := deployment.ObjectRef{Key: original.Step.Key, Generation: original.Result.Generation, Revision: original.Result.Revision}
	b, ok := a.Binding(ref)
	if !ok {
		return
	}
	source, _ := a.BindingSource(b.Digest())
	o := deployment.Observation{Cluster: x.f.p.Cluster, Plan: source.Plan, Operation: source.Operation, Key: ref.Key, Native: original.Native, Owner: original.Step.Owner, Command: source.Command, Generation: ref.Generation, Revision: ref.Revision, Sequence: 1, At: x.at, Stopped: true, Gone: true, Released: true}
	if old := original.Observation; old != nil {
		o.Native, o.Sequence = old.Native, old.Sequence+1
	}
	if o.Native == "" {
		o.Native = fmt.Sprintf("native-%d", ref.Generation)
	}
	o.Signature = ed25519.Sign(x.key(), deployment.ObservationBytes(o))
	x.release = &AppBindingRelease{Digest: b.Digest()}
	x.report("release-inputs", ref.Key, nil, &o)
	x.release = nil
}

// releaseAddresses fences and releases the original's held addresses.
func (x *appScenario) releaseAddresses(key, native string) {
	x.t.Helper()
	a, _, _ := x.view()
	allocations, err := a.NetworkRetirementAllocations("tenant", x.app, key)
	if err != nil {
		x.t.Fatal(err)
	}
	if len(allocations) == 0 {
		return
	}
	x.report("retire-addresses", key, &AppRetirementProgress{Phase: "fence"}, nil)
	// The DNS owner projects the fence and closes its consumer of the address.
	x.projectDNS()
	a, _, _ = x.view()
	var proofs []services.AddressOwnerClose
	for _, allocation := range allocations {
		fence, ok := a.network.Authority.AddressRetirement(allocation)
		if !ok {
			x.t.Fatal("original address fence missing")
		}
		proof := services.AddressOwnerClose{Cluster: x.f.p.Cluster, Target: fence.ID, Epoch: fence.Epoch, Owner: [32]byte(x.key().Public().(ed25519.PublicKey)), Boot: [32]byte{1}, At: int64(x.at), Native: native, Fenced: true, Stopped: true}
		proof.Signature = ed25519.Sign(x.key(), services.AddressOwnerCloseBytes(proof))
		proofs = append(proofs, proof)
	}
	x.report("retire-addresses", key, &AppRetirementProgress{Phase: "release", Addresses: proofs}, nil)
}

// applyAllowed prepares, sends, commits, collects and observes (healthy)
// every stage the current wave allows. It reports whether anything moved.
func (x *appScenario) applyAllowed() bool {
	x.t.Helper()
	return x.applyAllowedExcept("")
}

// applyAllowedExcept leaves the steps of one kind unsent.
func (x *appScenario) applyAllowedExcept(kind string) bool {
	x.t.Helper()
	moved := false
	_, _, e := x.view()
	for _, step := range e.Steps() {
		_, _, e = x.view()
		stage, _ := e.Stage(step.Key)
		if step.Kind == kind || !e.ReplacementAllows(step.Key) || stage.Result != nil && stage.Observation != nil && !stage.Held() {
			continue
		}
		if stage.Command == nil {
			x.report("prepare", step.Key, nil, nil)
			_, _, e = x.view()
			stage, _ = e.Stage(step.Key)
		}
		if stage.Result == nil {
			x.report("send", step.Key, nil, nil)
			_, _, e = x.view()
			stage, _ = e.Stage(step.Key)
			if result := x.apply(*stage.Command); result.Code != state.Applied {
				x.t.Fatalf("step mutation %s (renew %v) refused: %v", step.Key, stage.Command.Renew, result)
			}
			x.report("collect", step.Key, nil, nil)
			if step.Kind == "task" {
				// The owner binds the Task's inputs before it starts it.
				x.report("bind-inputs", step.Key, nil, nil)
				x.permit(step.Key)
			}
			_, _, e = x.view()
			stage, _ = e.Stage(step.Key)
		}
		if stage.Result == nil {
			continue
		}
		o := deployment.Observation{Cluster: x.f.p.Cluster, Plan: e.Blueprint().Digest(), Operation: e.ActiveOperation(), Key: step.Key, Native: fmt.Sprintf("native-%d", stage.Result.Generation), Owner: [32]byte(x.key().Public().(ed25519.PublicKey)), Command: state.Digest(*stage.Command), Generation: stage.Result.Generation, Revision: stage.Result.Revision, Sequence: 1, At: x.at, Applied: true, Healthy: true}
		if stage.Observation != nil && stage.Observation.Command == o.Command {
			o.Sequence = stage.Observation.Sequence + 1
		}
		o.Signature = ed25519.Sign(x.key(), deployment.ObservationBytes(o))
		x.report("observe", step.Key, nil, &o)
		moved = true
	}
	return moved
}

// permit asks for the start permit of key's current generation the way the
// owner does before it materializes the Task's inputs and starts it.
func (x *appScenario) permit(key string) {
	x.t.Helper()
	a, _, _ := x.view()
	o := x.f.s.Object(key)
	ref := deployment.ObjectRef{Key: key, Generation: o.Generation, Revision: o.Revision}
	b, ok := a.Binding(ref)
	if !ok {
		x.t.Fatalf("no binding for %s generation %d", key, o.Generation)
	}
	if _, err := x.f.p.AppBindingPermit(x.f.s, [32]byte(x.key().Public().(ed25519.PublicKey)), AppBindingRequest{Task: ref, Digest: b.Digest(), At: int64(x.at)}); err != nil {
		x.t.Fatalf("binding permit %s generation %d: %v", key, o.Generation, err)
	}
}

// run drives the active operation to Succeeded.
func (x *appScenario) run() {
	x.t.Helper()
	for round := 0; round < 64; round++ {
		_, i, e := x.view()
		switch e.Status() {
		case "Succeeded":
			return
		case "Failed", "Closed":
			x.t.Fatalf("operation %s ended %s", e.ActiveOperation(), e.Status())
		}
		if _, retiring := i.Retirement(); retiring {
			x.closeOriginals()
			continue
		}
		if x.applyAllowed() {
			continue
		}
		if _, ok := e.Replacement(); ok && i.ReplacementReady(x.at) {
			x.report("advance-wave", "", nil, nil)
			continue
		}
		x.report("finish", "", nil, nil)
	}
	_, _, e := x.view()
	x.t.Fatalf("operation %s did not finish: %s", e.ActiveOperation(), e.Status())
}

// edit accepts a new deploy of the app's current input after change, the
// way a web or CLI edit uploads it, and records the commands.
func (x *appScenario) edit(id string, change func(*deployment.Compose)) {
	x.t.Helper()
	input := x.input()
	change(&input)
	x.deploy(id, input)
}

// input is the compose input of the current execution.
func (x *appScenario) input() deployment.Compose {
	x.t.Helper()
	_, _, e := x.view()
	raw, _ := e.Blueprint().Encode()
	var record struct{ Input deployment.Compose }
	if json.Unmarshal(raw, &record) != nil {
		x.t.Fatal("current input")
	}
	return record.Input
}

// takeoverApp is the app the planner treats as one it may take over.
func (x *appScenario) takeoverApp() string {
	if slices.Contains(x.features, buildinfo.AppDeploymentTakeoverV1) {
		return x.app
	}
	return ""
}

// deploy plans input and begins it as operation id, planning as sfcd does
// when the entries name the takeover.
func (x *appScenario) deploy(id string, input deployment.Compose) {
	x.t.Helper()
	catalog, _ := x.f.p.Catalog(x.f.s)
	planning, err := x.f.p.appPlanningWith(x.f.s, "admin", "tenant", x.takeoverApp(), slices.Contains(x.features, buildinfo.AppTakeoverAddressesV1), slices.Contains(x.features, buildinfo.AppTakeoverInputsV1))
	if err != nil {
		x.t.Fatal(err)
	}
	plan, err := deployment.CompileApp(input, catalog, planning)
	if err != nil {
		x.t.Fatal(err)
	}
	raw, err := plan.Encode()
	if err != nil {
		x.t.Fatal(err)
	}
	x.begin(id, raw)
}

// begin uploads the plan artifact raw and begins it as operation id.
func (x *appScenario) begin(id string, raw []byte) {
	x.t.Helper()
	x.change(id+"-upload", "begin-app-upload", 0, AppUploadBegin{Tenant: "tenant", App: x.app, Deployment: "deploy", ID: id, Length: len(raw), Digest: sha256.Sum256(raw)})
	for start, index := 0, 0; start < len(raw); start, index = start+deployment.ArtifactPartBytes, index+1 {
		x.change(fmt.Sprintf("%s-part-%d", id, index), "put-app-part", uint64(index+1), AppUploadPart{Tenant: "tenant", ID: id, Index: index, Data: raw[start:min(len(raw), start+deployment.ArtifactPartBytes)]})
	}
	a, _, _ := x.view()
	entry := a.entries[appKey("tenant", x.app)]
	target := entry.beginTarget()
	x.change(id+"-begin", "begin-app", entry.Inventory.Revision(), AppBegin{Target: &target, Tenant: "tenant", App: x.app, Deployment: "deploy", Upload: id, Operation: id})
}

// change applies one admin user change, as the fixture does, and records it.
func (x *appScenario) change(request, action string, expected uint64, payload any) {
	x.t.Helper()
	raw, err := ChangeBytes(action, "admin", expected, payload)
	if err != nil {
		x.t.Fatal(err)
	}
	var change Change
	_ = json.Unmarshal(raw, &change)
	op := UserOperation{Schema: 1, Session: x.f.session, At: 2, Epoch: x.f.s.ModuleEpoch(), RequestID: request, RootRevision: x.f.s.Object(CommandKey(action)).Revision, Change: change}
	op.Signature = ed25519.Sign(x.f.admin, OperationBytes(op))
	cmd, err := op.SignedCommand()
	if err != nil {
		x.t.Fatal(err)
	}
	if !x.cluster.Empty() {
		if cmd.Features, err = x.f.p.CommandFeatures(op, x.f.s, x.cluster); err != nil {
			x.t.Fatal(err)
		}
	}
	if len(x.features) != 0 {
		cmd.Features, _ = buildinfo.NewFeatures(append(cmd.Features.List(), x.features...)...)
	}
	if result := x.apply(cmd); result.Code != state.Applied {
		x.t.Fatalf("%s refused: %v (%s)", action, result, ExplainAppChange(x.f.p, x.f.s, op))
	}
}

// replay applies every recorded command again on the starting snapshot and
// requires the same state, as a node restart replays its Raft log.
func (x *appScenario) replay() {
	x.t.Helper()
	s, err := state.Decode(x.start)
	if err != nil {
		x.t.Fatal(err)
	}
	for _, cmd := range x.commands {
		s, _, err = state.ApplyTransactional(s, s.Index()+1, cmd, x.f.p.ValidateManaged, x.f.p.Reduce, x.f.p.AdmitModule, x.f.p.AdmitAppMutation, x.f.p.AdmitAppPatch)
		if err != nil {
			x.t.Fatal(err)
		}
	}
	want, _ := state.Encode(x.f.s)
	got, _ := state.Encode(s)
	if !bytes.Equal(want, got) {
		x.t.Fatal("Raft replay differs from the durable state")
	}
}

// TestAppScenarioSurgeLateReport reports the new generation between the
// original's Gone and the finish of its retirement, and checks the replay.
func TestAppScenarioSurgeLateReport(t *testing.T) {
	f, app := beginImageReplacement(t)
	x := newAppScenario(t, f, app)
	x.lateReport = true
	x.run()
	x.replay()
}

// TestAppScenarioLiveEdits runs the lab's live edits: an image change, then
// a resource-only change of the same app, and checks the replay. The surge
// run stops after the first edit: closing a surged original's fresh address
// needs the DNS consumers' close receipts from both servers' runtimes, which
// this reducer-only scenario does not fake.
func TestAppScenarioLiveEdits(t *testing.T) {
	for _, surge := range []bool{true, false} {
		t.Run(fmt.Sprintf("surge=%v", surge), func(t *testing.T) {
			planTaskSurge = surge
			t.Cleanup(func() { planTaskSurge = true })
			f, app := beginImageReplacement(t)
			x := newAppScenario(t, f, app)
			x.run()
			if !surge {
				x.edit("resources", func(c *deployment.Compose) {
					web := c.Services["web"]
					web.CPUs, web.Memory = "0.2", "50331648"
					c.Services["web"] = web
				})
				x.run()
			}
			x.replay()
		})
	}
}

// The plan its own plan request makes is taken by begin-app on a cluster with
// every planning feature, with a run-once service and without one, also when
// the plan was made before the cluster had app-oneshot-edge. A verdict the plan
// records and the request leaves out would refuse the deploy as PLAN_CONFLICT.
func TestAppScenarioPlanRequestMatchesBeginWithEveryFeature(t *testing.T) {
	for name, c := range map[string]struct{ once, before bool }{
		"plain": {}, "run once": {once: true}, "run once, planned before": {once: true, before: true},
	} {
		t.Run(name, func(t *testing.T) {
			f, app := beginImageReplacement(t)
			x := newAppScenario(t, f, app)
			x.run()
			x.cluster = buildinfo.MustFeatures(planningFeatures...)
			input := x.input()
			for service, s := range input.Services {
				s.Image = strings.ReplaceAll(s.Image, strings.Repeat("a", 64), strings.Repeat("b", 64))
				input.Services[service] = s
			}
			if c.once {
				names := slices.Sorted(maps.Keys(input.Services))
				once := input.Services[names[0]]
				once.DependsOn, once.DNS, once.DNSSearch = nil, nil, nil
				input.Services["once"] = once
				waits := input.Services[names[0]]
				waits.DependsOn = maps.Clone(waits.DependsOn)
				if waits.DependsOn == nil {
					waits.DependsOn = map[string]deployment.ServiceDependency{}
				}
				waits.DependsOn["once"] = deployment.ServiceDependency{Condition: "service_completed_successfully"}
				input.Services[names[0]] = waits
			}
			document, err := yaml.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			planned := x.cluster
			if c.before {
				planned = planned.Without(buildinfo.MustFeatures(buildinfo.AppOneShotEdgeV1))
			}
			raw, err := x.f.p.AppPlanArtifactWith(x.f.s, x.f.session, 2, "tenant", AppPlanRequest{Document: document, Deployment: "deploy"}, AppPlanOptionsFor(planned))
			if err != nil {
				t.Fatal(err)
			}
			b, err := deployment.DecodeBlueprint(raw)
			if err != nil || b.RunOnceEdges() != (c.once && !c.before) {
				t.Fatal("recorded verdict", b.RunOnceEdges(), err)
			}
			x.begin("planned", raw)
		})
	}
}

// Every switch of the plan options is on for a cluster that has every planning
// feature: a new one that AppPlanOptionsFor leaves out fails here.
func TestAppPlanOptionsForSetsEverySwitch(t *testing.T) {
	v := reflect.ValueOf(AppPlanOptionsFor(buildinfo.MustFeatures(planningFeatures...)))
	for i := range v.NumField() {
		if v.Field(i).Kind() == reflect.Bool && v.Type().Field(i).Name != "NoIngressWeights" && !v.Field(i).Bool() {
			t.Error(v.Type().Field(i).Name)
		}
	}
}
