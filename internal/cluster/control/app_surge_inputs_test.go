// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// tryProgress sends one node progress report and returns the FSM verdict
// instead of failing on a refusal, so a sequence can show where it stops.
func tryProgress(t *testing.T, f *backupCoreFixture, app, action, key string) (state.Result, error) {
	t.Helper()
	return tryProgressImages(t, f, app, action, key, nil)
}

func tryProgressImages(t *testing.T, f *backupCoreFixture, app, action, key string, images []deployment.ImageResolution) (state.Result, error) {
	t.Helper()
	return tryReport(t, f, app, action, key, images, nil)
}

func tryReport(t *testing.T, f *backupCoreFixture, app, action, key string, images []deployment.ImageResolution, observation *deployment.Observation) (state.Result, error) {
	t.Helper()
	apps, _ := f.p.Apps(f.s)
	i, _ := apps.Inventory("tenant", app)
	x, _ := apps.Execution("tenant", app)
	r := AppProgress{Schema: 1, Cluster: f.p.Cluster, Reporter: [32]byte(f.node.Public().(ed25519.PublicKey)), Tenant: "tenant", App: app, Operation: x.ActiveOperation(), Key: key, Action: action, Expected: i.Revision(), At: 10, Epoch: f.s.ModuleEpoch(), RootRevision: f.s.Object(AppsKey).Revision, RequestID: fmt.Sprintf("surge-inputs-%d-%s", f.s.Index(), action), Images: images, Observation: observation}
	if run := runOf(f); run != nil && run.carry {
		r.InputsCarry = true
	}
	if StageReport(r.Action) {
		r.Stage = f.p.StageDigest(f.s, r.Tenant, r.App, r.Key)
	}
	r.Signature = ed25519.Sign(f.node, AppProgressBytes(r))
	cmd, err := r.Command()
	if err != nil {
		t.Fatal(err)
	}
	// The node's verdict is the one it computes on its own view before the
	// entry commits (ExplainAppReduce); the FSM's is the committed one.
	explained := f.p.ExplainAppReduce(f.s, cmd)
	next, result, err := state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
	if err == nil && result.Code == state.Applied {
		f.s = next
	}
	if run := runOf(f); run != nil {
		run.record(action, key, explained, result, err)
	}
	return result, err
}

// driveStage runs one stage through prepare, send, the original mutation and
// collect; a Task stage also binds its inputs. It returns the first refusal.
func driveStage(t *testing.T, f *backupCoreFixture, app, key, kind string) string {
	t.Helper()
	step := func(action string) string {
		r, err := tryProgress(t, f, app, action, key)
		if err != nil || r.Code != state.Applied {
			return fmt.Sprintf("%s %s: code=%v err=%v", action, key, r.Code, err)
		}
		return ""
	}
	if why := step("prepare"); why != "" {
		return why
	}
	apps, _ := f.p.Apps(f.s)
	x, _ := apps.Execution("tenant", app)
	if s, _ := x.Stage(key); s.Result == nil {
		if why := step("send"); why != "" {
			return why
		}
		apps, _ = f.p.Apps(f.s)
		x, _ = apps.Execution("tenant", app)
		s, _ = x.Stage(key)
		var result state.Result
		var err error
		f.s, result, err = state.ApplyTransactional(f.s, f.s.Index()+1, *s.Command, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
		if err != nil || result.Code != state.Applied {
			return fmt.Sprintf("mutation %s: code=%v err=%v", key, result.Code, err)
		}
		if why := step("collect"); why != "" {
			return why
		}
	}
	return ""
}

// observeStage is the owner's first observation of a stage: applied, healthy.
func observeStage(t *testing.T, f *backupCoreFixture, app, key, kind string) string {
	t.Helper()
	apps, _ := f.p.Apps(f.s)
	x, _ := apps.Execution("tenant", app)
	s, _ := x.Stage(key)
	o := deployment.Observation{Cluster: f.p.Cluster, Plan: x.Blueprint().Digest(), Operation: x.ActiveOperation(), Key: key, Native: "mock-native-" + kind, Owner: [32]byte(f.node.Public().(ed25519.PublicKey)), Command: state.Digest(*s.Command), Generation: s.Result.Generation, Revision: s.Result.Revision, Sequence: 1, At: 10, Applied: true, Healthy: true}
	o.Signature = ed25519.Sign(f.node, deployment.ObservationBytes(o))
	if r, err := tryReport(t, f, app, "observe", key, nil, &o); err != nil || r.Code != state.Applied {
		return fmt.Sprintf("observe %s: code=%v err=%v why=%s", key, r.Code, err, x.ObserveRefusal(x.Revision(), o, 10))
	}
	return ""
}

// observeAll observes every stage the replacement wave allows.
func observeAll(t *testing.T, f *backupCoreFixture, app string) string {
	t.Helper()
	apps, _ := f.p.Apps(f.s)
	x, _ := apps.Execution("tenant", app)
	steps := x.Steps()
	slices.SortStableFunc(steps, func(a, b deployment.Step) int { return strings.Compare(a.Kind, b.Kind) }) // inputs before task
	for _, s := range steps {
		if s.Kind == "network-ref" || !x.ReplacementAllows(s.Key) {
			continue
		}
		if why := observeStage(t, f, app, s.Key, s.Kind); why != "" {
			return why
		}
	}
	return ""
}

// bindTasks binds the inputs of every Task stage once its inputs stage is
// applied (the node's bind-inputs report).
func bindTasks(t *testing.T, f *backupCoreFixture, app string) string {
	t.Helper()
	apps, _ := f.p.Apps(f.s)
	x, _ := apps.Execution("tenant", app)
	for _, s := range x.Steps() {
		if s.Kind != "task" || !x.ReplacementAllows(s.Key) {
			continue
		}
		// Only a Task whose inputs stage is applied binds; one already
		// observed was bound.
		task, _ := x.Stage(s.Key)
		inputs, _ := x.Stage("workload/inputs/" + strings.TrimPrefix(s.Key, "workload/task/"))
		if task.Result == nil || task.Observation != nil || inputs.Result == nil {
			continue
		}
		if r, err := tryProgress(t, f, app, "bind-inputs", s.Key); err != nil || r.Code != state.Applied {
			return fmt.Sprintf("bind-inputs %s: code=%v err=%v", s.Key, r.Code, err)
		}
	}
	return ""
}
