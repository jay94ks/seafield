// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// An in-place Task update (same generation, new revision: aliases, or an
// sfev-only secret change) is collected, bound, observed and finished through
// the actual control FSM and validator. Collect used to be refused as Invalid:
// the binding source still named the older revision until bind-inputs.
func TestInPlaceTaskUpdateCollects(t *testing.T) {
	f := managedDNSTaskCoreFixture(t)
	const app = "first"
	task := managedDNSTaskCoreBegin(t, f, app, "10.80.1.2", "web")
	managedDNSTaskCoreSubmit(t, f, app, deployment.ResourceKey("network-ref", "tenant", app, "lan/node-a"), true, state.Applied)
	applyDNSCoreReport(t, f, managedDNSCoreReport(t, f, f.node), state.Applied)
	managedDNSTaskCoreSubmit(t, f, app, task, true, state.Applied)
	managedDNSTaskCoreProgress(t, f, app, "bind-inputs", task, nil)
	managedDNSTaskCoreProgress(t, f, app, "finish", "", nil)
	before := f.s.Object(task)
	apps, _ := f.p.Apps(f.s)
	digest := apps.sources[0].Digest
	running := AppBindingRequest{Task: deployment.ObjectRef{Key: task, Generation: before.Generation, Revision: before.Revision}, Digest: digest}
	if f.p.AppSocketSuperseded(f.s, running) {
		t.Fatal("the running task's request reads as superseded")
	}
	e, _ := apps.Execution("tenant", app)
	raw, _ := e.Blueprint().Encode()
	var record struct{ Input deployment.Compose }
	if json.Unmarshal(raw, &record) != nil {
		t.Fatal("original input")
	}
	service := record.Input.Services["web"]
	lan := service.Networks["lan"]
	lan.Aliases = []string{"web", "web2"}
	service.Networks["lan"] = lan
	record.Input.Services["web"] = service
	catalog, _ := f.p.Catalog(f.s)
	planning, err := f.p.AppPlanning(f.s, "admin", "tenant")
	if err != nil {
		t.Fatal(err)
	}
	planning.Project, planning.Deployment = app, "deploy"
	plan, err := deployment.CompileApp(record.Input, catalog, planning)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = plan.Encode()
	f.apply("update-upload", "begin-app-upload", 0, AppUploadBegin{Tenant: "tenant", App: app, Deployment: "deploy", ID: "update", Length: len(raw), Digest: sha256.Sum256(raw)}, state.Applied)
	for start, index := 0, 0; start < len(raw); start, index = start+deployment.ArtifactPartBytes, index+1 {
		f.apply(fmt.Sprintf("update-part-%d", index), "put-app-part", uint64(index+1), AppUploadPart{Tenant: "tenant", ID: "update", Index: index, Data: raw[start:min(len(raw), start+deployment.ArtifactPartBytes)]}, state.Applied)
	}
	apps, _ = f.p.Apps(f.s)
	entry := apps.entries[appKey("tenant", app)]
	target := entry.beginTarget()
	f.apply("accept-update", "begin-app", entry.Inventory.Revision(), AppBegin{Target: &target, Tenant: "tenant", App: app, Deployment: "deploy", Upload: "update", Operation: "update"}, state.Applied)
	network := deployment.ResourceKey("network-ref", "tenant", app, "lan/node-a")
	managedDNSTaskCoreProgress(t, f, app, "prepare", network, nil)
	inPlaceObserve(t, f, app, network)
	managedDNSTaskCoreSubmit(t, f, app, task, false, state.Applied)
	// The redeploy applied the task's new revision; the running socket's
	// request is superseded (a pending renewal), not withdrawn.
	if !f.p.AppSocketSuperseded(f.s, running) {
		t.Fatal("an in-place update's applied task does not supersede the running request")
	}
	managedDNSTaskCoreProgress(t, f, app, "collect", task, nil)
	after := f.s.Object(task)
	if after.Generation != before.Generation || after.Revision <= before.Revision {
		t.Fatal("not an in-place update", before, after)
	}
	{
		// Until bind-inputs moved the binding, the update is not done.
		saved := f.s
		inPlaceObserve(t, f, app, task)
		apps, _ := f.p.Apps(f.s)
		i, _ := apps.Inventory("tenant", app)
		e, _ := apps.Execution("tenant", app)
		r := AppProgress{Schema: 1, Cluster: f.p.Cluster, Reporter: [32]byte(f.node.Public().(ed25519.PublicKey)), Tenant: "tenant", App: app, Operation: e.ActiveOperation(), Action: "finish", Expected: i.Revision(), At: 10, Epoch: f.s.ModuleEpoch(), RootRevision: f.s.Object(AppsKey).Revision, RequestID: "early-finish"}
		r.Signature = ed25519.Sign(f.node, AppProgressBytes(r))
		cmd, _ := r.Command()
		_, result, err := state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
		if err != nil || result.Code == state.Applied {
			t.Fatal("finished before the binding followed the update", result, err)
		}
		f.s = saved
	}
	managedDNSTaskCoreProgress(t, f, app, "bind-inputs", task, nil)
	apps, _ = f.p.Apps(f.s)
	if len(apps.sources) != 1 || apps.sources[0].Task.Revision != after.Revision || apps.sources[0].Digest != digest {
		t.Fatal("binding did not follow the in-place update", apps.sources)
	}
	inPlaceObserve(t, f, app, task)
	managedDNSTaskCoreProgress(t, f, app, "finish", "", nil)
}

func inPlaceObserve(t *testing.T, f *backupCoreFixture, app, key string) {
	t.Helper()
	apps, _ := f.p.Apps(f.s)
	inventory, _ := apps.Inventory("tenant", app)
	execution, _ := apps.Execution("tenant", app)
	summary, _ := inventory.Active()
	stage, _ := execution.Stage(key)
	observation := deployment.Observation{Cluster: f.p.Cluster, Plan: summary.Plan, Operation: execution.ActiveOperation(), Key: key, Native: "mock-native-" + app, Owner: [32]byte(f.node.Public().(ed25519.PublicKey)), Command: state.Digest(*stage.Command), Generation: stage.Result.Generation, Revision: stage.Result.Revision, Sequence: 2, At: 10, Applied: true, Healthy: true}
	observation.Signature = ed25519.Sign(f.node, deployment.ObservationBytes(observation))
	managedDNSTaskCoreProgress(t, f, app, "observe", key, &observation)
}
