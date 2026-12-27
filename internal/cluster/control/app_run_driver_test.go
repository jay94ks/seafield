// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/deployment"
)

// appRun drives one app's execution through the FSM the way the owners do:
// every step is prepared, sent, its original command applied, collected, and
// its owner's applied-and-healthy observation reported. Its refusals are
// kept, never fatal, so a scenario can assert where an execution stops.
type appRun struct {
	t     *testing.T
	f     *backupCoreFixture
	keys  map[[32]byte]ed25519.PrivateKey
	app   string
	seq   int
	stuck []string // "kind key action: code" of every refused report or command
	// tagBase shifts the digests the tags resolve to; running, when set, is
	// the image digest a task's observation reports.
	tagBase int
	running string
	// routeSet makes the resolve-images report name the route-set and
	// line-close verdicts, as the leader's does.
	routeSet bool
}

func newAppRun(t *testing.T, f *backupCoreFixture, nodeKeys map[string]ed25519.PrivateKey, app string) *appRun {
	keys := map[[32]byte]ed25519.PrivateKey{}
	for _, k := range nodeKeys {
		keys[[32]byte(k.Public().(ed25519.PublicKey))] = k
	}
	return &appRun{t: t, f: f, keys: keys, app: app}
}

// begin uploads the planned document and begins the app with features.
func (r *appRun) begin(doc []byte, features buildinfo.Features, opts AppPlanOptions) {
	t, f := r.t, r.f
	t.Helper()
	raw, err := f.p.AppPlanArtifactWith(f.s, f.session, 10, "tenant", AppPlanRequest{Document: doc, Project: r.app, Deployment: "deploy"}, opts)
	if err != nil {
		t.Fatal("plan:", err)
	}
	r.seq++
	up := fmt.Sprintf("%s-up-%d", r.app, r.seq)
	f.apply(up+"-begin", "begin-app-upload", 0, AppUploadBegin{Tenant: "tenant", App: r.app, Deployment: "deploy", ID: up, Length: len(raw), Digest: sha256.Sum256(raw)}, state.Applied)
	for index, start := 0, 0; start < len(raw); index, start = index+1, start+deployment.ArtifactPartBytes {
		f.apply(fmt.Sprintf("%s-part-%d", up, index), "put-app-part", uint64(index+1), AppUploadPart{Tenant: "tenant", ID: up, Index: index, Data: raw[start:min(len(raw), start+deployment.ArtifactPartBytes)]}, state.Applied)
	}
	_, command := signedBeginCAS(t, f, fmt.Sprintf("%s-begin-%d", r.app, r.seq), 0, f.s.Object(AppsKey).Revision, AppBegin{Tenant: "tenant", App: r.app, Deployment: "deploy", Upload: up, Operation: fmt.Sprintf("%s-op-%d", r.app, r.seq)})
	command.Features = features
	applyDownCAS(t, f, command, state.Applied)
}

func (r *appRun) execution() (Apps, deployment.Execution) {
	apps, _ := r.f.p.Apps(r.f.s)
	e, _ := apps.Execution("tenant", r.app)
	return apps, e
}

func (r *appRun) progress(step deployment.Step, action string, observation *deployment.Observation) state.Result {
	t, f := r.t, r.f
	apps, e := r.execution()
	i, _ := apps.Inventory("tenant", r.app)
	key := r.keys[step.Owner]
	r.seq++
	p := AppProgress{Schema: 1, Cluster: f.p.Cluster, Reporter: [32]byte(key.Public().(ed25519.PublicKey)), Tenant: "tenant", App: r.app, Operation: e.ActiveOperation(), Key: step.Key, Action: action, Observation: observation, Expected: i.Revision(), At: 1 << 40, Epoch: f.s.ModuleEpoch(), RootRevision: f.s.Object(AppsKey).Revision, RequestID: fmt.Sprintf("%s-%d-%s", r.app, r.seq, action), GatewayConsumers: true, FollowedAbsent: true, InputsCarry: true}
	if StageReport(p.Action) {
		p.Stage = f.p.StageDigest(f.s, p.Tenant, p.App, p.Key)
	}
	p.Signature = ed25519.Sign(key, AppProgressBytes(p))
	cmd, err := p.Command()
	if err != nil {
		t.Fatal(err)
	}
	explained := f.p.ExplainAppReduce(f.s, cmd)
	var result state.Result
	f.s, result, err = state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
	if err != nil {
		t.Fatal(err)
	}
	if result.Code != state.Applied {
		r.stuck = append(r.stuck, fmt.Sprintf("%s %s %s: code=%d %s [node: %s]", step.Kind, step.Key, action, result.Code, result.Reason, explained))
	}
	return result
}

// resolveImages reports the tags' resolutions (a digest per tag) when the
// execution waits for them, as the leader's resolver does.
func (r *appRun) resolveImages() {
	t, f := r.t, r.f
	t.Helper()
	apps, e := r.execution()
	if !e.ImagesPending() {
		return
	}
	var images []deployment.ImageResolution
	for i, tag := range e.TagImages() {
		images = append(images, deployment.ImageResolution{Ref: tag, Digest: fmt.Sprintf("%s@sha256:%064x", strings.SplitN(tag, ":", 2)[0], r.tagBase+i+1)})
	}
	i, _ := apps.Inventory("tenant", r.app)
	r.seq++
	p := AppProgress{Schema: 1, Cluster: f.p.Cluster, Reporter: [32]byte(f.node.Public().(ed25519.PublicKey)), Tenant: "tenant", App: r.app, Operation: e.ActiveOperation(), Action: "resolve-images", Expected: i.Revision(), At: 1 << 40, Epoch: f.s.ModuleEpoch(), RootRevision: f.s.Object(AppsKey).Revision, RequestID: fmt.Sprintf("%s-images-%d", r.app, r.seq), Images: images, IngressShared: true, BindingNeeds: true, RouteSet: r.routeSet, LineClose: r.routeSet}
	p.Signature = ed25519.Sign(f.node, AppProgressBytes(p))
	cmd, err := p.Command()
	if err != nil {
		t.Fatal(err)
	}
	explained := f.p.ExplainAppReduce(f.s, cmd)
	var result state.Result
	f.s, result, err = state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
	if err != nil || result.Code != state.Applied {
		t.Fatalf("resolve-images: code=%d err=%v [node: %s]", result.Code, err, explained)
	}
}

// advance moves one step along prepare, send, its command, collect and the
// owner's observation as far as the FSM lets it, and reports whether it
// completed. A refusal stops it for this pass (a dependency may be pending).
func (r *appRun) advance(step deployment.Step, phase map[string]int) bool {
	t, f := r.t, r.f
	t.Helper()
	for {
		_, e := r.execution()
		stage, _ := e.Stage(step.Key)
		switch phase[step.Key] {
		case 0, 1:
			action := []string{"prepare", "send"}[phase[step.Key]]
			if res := r.progress(step, action, nil); res.Code != state.Applied {
				return false
			}
		case 2:
			if stage.Command != nil && !stage.Noop {
				var result state.Result
				var err error
				refused := ""
				traced := func(b, a state.State, c state.Command) error {
					st, e := f.p.ValidateManagedStage(b, a, c)
					if e != nil {
						refused = fmt.Sprintf(" validate stage=%q err=%v", st, e)
					}
					return e
				}
				f.s, result, err = state.ApplyTransactional(f.s, f.s.Index()+1, *stage.Command, traced, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
				if err != nil {
					t.Fatal(err)
				}
				if result.Code != state.Applied {
					refused += fmt.Sprintf(" actor=%q epoch=%d req=%q expected=%d delete=%v renew=%v", stage.Command.Actor, stage.Command.Epoch, stage.Command.RequestID, stage.Command.Expected, stage.Command.Delete, stage.Command.Renew) + " module step=" + state.ExplainModule(f.s, *stage.Command, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitAppPatch)
					r.stuck = append(r.stuck, fmt.Sprintf("%s %s command: code=%d %s%s", step.Kind, step.Key, result.Code, result.Reason, refused))
					return false
				}
			}
		case 3:
			if res := r.progress(step, "collect", nil); res.Code != state.Applied {
				return false
			}
		case 4:
			o := deployment.Observation{Cluster: f.p.Cluster, Plan: e.Blueprint().Digest(), Operation: e.ActiveOperation(), Key: step.Key, Native: "native-" + step.Kind, Owner: step.Owner, Command: state.Digest(*stage.Command), Generation: stage.Result.Generation, Revision: stage.Result.Revision, Sequence: 1, At: 1 << 20, Applied: true, Healthy: true, Facts: e.Facts()}
			if step.Kind == "task" && r.running != "" {
				o.TaskFact = &containerops.TaskFact{State: "running", ImageDigest: r.running}
			}
			// A listener reports the backends it serves: every followed Task
			// at the result it committed.
			for _, key := range step.Identity {
				if step.Kind != "ingress" {
					break
				}
				task, _ := e.Stage(key)
				if task.Result != nil {
					o.IngressBackends = append(o.IngressBackends, deployment.ObjectRef{Key: key, Generation: task.Result.Generation, Revision: task.Result.Revision})
				}
			}
			o.Signature = ed25519.Sign(r.keys[step.Owner], deployment.ObservationBytes(o))
			if res := r.progress(step, "observe", &o); res.Code != state.Applied {
				return false
			}
		default:
			return true
		}
		phase[step.Key]++
	}
}

// drive runs passes over the plan's steps until one completes nothing new,
// and returns whether every step completed. r.stuck keeps the refusals of
// the last pass only.
func (r *appRun) drive() bool {
	r.resolveImages()
	_, e := r.execution()
	steps := e.Steps()
	phase := map[string]int{}
	for {
		r.stuck = nil
		moved := false
		for _, step := range steps {
			before := phase[step.Key]
			r.advance(step, phase)
			moved = moved || phase[step.Key] != before
		}
		done := true
		for _, step := range steps {
			done = done && phase[step.Key] >= 5
		}
		if done {
			r.stuck = nil
			return true
		}
		if !moved {
			for _, step := range steps {
				r.stuck = append(r.stuck, fmt.Sprintf("phase %d: %s", phase[step.Key], step.Key))
			}
			return false
		}
	}
}

// finish closes a completed execution (the owner's finish report).
func (r *appRun) finish() {
	t, f := r.t, r.f
	t.Helper()
	apps, e := r.execution()
	i, _ := apps.Inventory("tenant", r.app)
	r.seq++
	p := AppProgress{Schema: 1, Cluster: f.p.Cluster, Reporter: [32]byte(f.node.Public().(ed25519.PublicKey)), Tenant: "tenant", App: r.app, Operation: e.ActiveOperation(), Action: "finish", Expected: i.Revision(), At: 1 << 40, Epoch: f.s.ModuleEpoch(), RootRevision: f.s.Object(AppsKey).Revision, RequestID: fmt.Sprintf("%s-finish-%d", r.app, r.seq), GatewayConsumers: true, FollowedAbsent: true, InputsCarry: true}
	p.Signature = ed25519.Sign(f.node, AppProgressBytes(p))
	cmd, err := p.Command()
	if err != nil {
		t.Fatal(err)
	}
	explained := f.p.ExplainAppReduce(f.s, cmd)
	var result state.Result
	f.s, result, err = state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
	if err != nil || result.Code != state.Applied {
		var detail []string
		for _, step := range e.Steps() {
			st, _ := e.Stage(step.Key)
			detail = append(detail, fmt.Sprintf("%s completion=%v result=%v observation=%v waiting=%v", step.Key, step.Completion, st.Result != nil, st.Observation != nil, e.WaitingOn(step.Key, 1<<40)))
		}
		t.Fatalf("finish: code=%d err=%v [node: %s]\n%s", result.Code, err, explained, strings.Join(detail, "\n"))
	}
}

// replace deploys doc over the running app with features and opts, as
// `sfcli app deploy` of an edited file (replaceAll: with --replace-all); the new execution is open and
// undriven; the replacement's phase and the begin-app result are returned (a
// refused begin leaves the running execution as it was).
func (r *appRun) replace(doc []byte, replaceAll bool, features buildinfo.Features, opts AppPlanOptions) (string, state.Result) {
	t, f := r.t, r.f
	t.Helper()
	raw, err := f.p.AppPlanArtifactWith(f.s, f.session, 10, "tenant", AppPlanRequest{Document: doc, Project: r.app, Deployment: "deploy", ReplaceAll: replaceAll}, opts)
	if err != nil {
		t.Fatal("plan:", err)
	}
	r.seq++
	up := fmt.Sprintf("%s-replace-%d", r.app, r.seq)
	f.apply(up+"-begin", "begin-app-upload", 0, AppUploadBegin{Tenant: "tenant", App: r.app, Deployment: "deploy", ID: up, Length: len(raw), Digest: sha256.Sum256(raw)}, state.Applied)
	for index, start := 0, 0; start < len(raw); index, start = index+1, start+deployment.ArtifactPartBytes {
		f.apply(fmt.Sprintf("%s-part-%d", up, index), "put-app-part", uint64(index+1), AppUploadPart{Tenant: "tenant", ID: up, Index: index, Data: raw[start:min(len(raw), start+deployment.ArtifactPartBytes)]}, state.Applied)
	}
	apps, _ := f.p.Apps(f.s)
	entry := apps.entry(appKey("tenant", r.app))
	target := entry.beginTarget()
	raw, e := ChangeBytes("begin-app", "admin", entry.Inventory.Revision(), AppBegin{Target: &target, Tenant: "tenant", App: r.app, Deployment: "deploy", Upload: up, Operation: fmt.Sprintf("%s-rolling-%d", r.app, r.seq)})
	if e != nil {
		t.Fatal(e)
	}
	var change Change
	_ = json.Unmarshal(raw, &change)
	op := UserOperation{Schema: 1, Session: f.session, At: 2, Epoch: f.s.ModuleEpoch(), RequestID: up + "-accept", RootRevision: f.s.Object(CommandKey("begin-app")).Revision, Change: change}
	op.Signature = ed25519.Sign(f.admin, OperationBytes(op))
	cmd, e := op.SignedCommand()
	if e != nil {
		t.Fatal(e)
	}
	cmd.Features = features
	next, result, e := state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
	if e != nil {
		t.Fatal(e)
	}
	if result.Code == state.Applied {
		f.s = next
	}
	phase := ""
	apps, _ = f.p.Apps(f.s)
	inventory, _ := apps.Inventory("tenant", r.app)
	if x, ok := inventory.Execution(); ok {
		if rep, ok := x.Replacement(); ok {
			phase = rep.Phase
		}
	}
	return phase, result
}
