// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"gopkg.in/yaml.v3"
	"slices"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/access"
	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/schema"
	"github.com/jay94ks/seafield/internal/workload"
)

// A rollout whose first new container is never healthy is replaced by a deploy
// with another image; the abandoned generation is closed by its owner's report
// and the replayed log gives the same state.
func TestAppScenarioTakeover(t *testing.T) {
	f, app := beginImageReplacement(t)
	x := newAppScenario(t, f, app)
	x.features = []buildinfo.Feature{buildinfo.AppDeploymentTakeoverV1}
	x.applyAllowed()
	// Addresses of running originals are held once an applied entry has
	// named the feature, so one names it before the next plan is compiled.
	x.change("mark", "begin-app-upload", 0, AppUploadBegin{Tenant: "tenant", App: x.app, Deployment: "deploy", ID: "mark", Length: 1, Digest: sha256.Sum256([]byte("m"))})
	x.edit("fix", func(c *deployment.Compose) {
		web := c.Services["web"]
		web.Image = strings.ReplaceAll(web.Image, strings.Repeat("b", 64), strings.Repeat("c", 64))
		c.Services["web"] = web
	})
	x.applyAllowed()
	_, i, e := x.view()
	open := e.AbandonedOpen()
	if e.ActiveOperation() != "fix" || len(open) == 0 {
		t.Fatal("not taken over", e.ActiveOperation(), open)
	}
	for _, key := range open {
		r := x.abandonedGone("fix", key)
		// A report sent again, after the answer was lost, changes nothing.
		_, i, _ = x.view()
		r.Expected, r.RootRevision, r.RequestID = i.Revision(), x.f.s.Object(AppsKey).Revision, r.RequestID+"-again"
		r.Signature = ed25519.Sign(x.key(), AppProgressBytes(r))
		cmd, err := r.Command()
		if err != nil {
			t.Fatal(err)
		}
		if result := x.apply(cmd); result.Code != state.Applied {
			t.Fatal("the resent report was refused", result)
		}
		if _, after, _ := x.view(); after.Revision() != i.Revision() {
			t.Fatal("the resent report changed the inventory")
		}
	}
	if _, _, e = x.view(); len(e.AbandonedOpen()) != 0 {
		t.Fatal("still open", e.AbandonedOpen())
	}
	x.replay()
}

// The owner of an abandoned generation that left the cluster for good cannot
// sign for it: node cleanup lists the generation, and the leader's report
// lets it go with its binding.
func TestAppScenarioTakeoverOfARemovedServer(t *testing.T) {
	takeoverOfARemovedServer(t, false)
}

// The same with a down before the report: node cleanup stands for every
// owner signature, and the name deploys again on another server.
func TestAppScenarioDownDuringATakeoverOfARemovedServer(t *testing.T) {
	takeoverOfARemovedServer(t, true)
}

func takeoverOfARemovedServer(t *testing.T, down bool) {
	t.Helper()
	f, b, _ := managedDNSProjectionFixture(t)
	f.session.Scopes[0].Actions = append(f.session.Scopes[0].Actions, access.Deploy)
	f.session.Signature = ed25519.Sign(f.node, access.SessionBytes(f.session))
	resources, _ := f.p.Resources(f.s)
	for id, tenant := range []string{"", "tenant"} {
		for _, node := range []string{"node-a", "node-b"} {
			limit, _ := resources.Quotas.Limit(tenant, node)
			expected := limit.Revision
			limit.Revision, limit.Capacity = 0, workload.Resources{CPU: 4e9, Memory: 256 << 20}
			f.apply(fmt.Sprintf("%s-quota-%d", node, id), "set-node-quota", expected, limit, state.Applied)
			resources, _ = f.p.Resources(f.s)
		}
	}
	const app = "first"
	managedDNSTaskCoreBegin(t, f, app, "10.80.2.2", "web", func(c *deployment.Compose, _ *deployment.PlanningContext) {
		s := c.Services["web"]
		s.Sfc.Node = "node-b"
		a := s.Networks["lan"]
		a.IPv4 = ""
		s.Networks["lan"] = a
		c.Services["web"] = s
	})
	x := newAppScenario(t, f, app)
	x.node = b
	x.run()
	x.features = []buildinfo.Feature{buildinfo.AppDeploymentTakeoverV1}
	image := func(digit string) func(*deployment.Compose) {
		return func(c *deployment.Compose) {
			web := c.Services["web"]
			web.Image = web.Image[:len(web.Image)-64] + strings.Repeat(digit, 64)
			c.Services["web"] = web
		}
	}
	x.change("mark", "begin-app-upload", 0, AppUploadBegin{Tenant: "tenant", App: app, Deployment: "deploy", ID: "mark", Length: 1, Digest: sha256.Sum256([]byte("m"))})
	x.edit("stuck", image("b"))
	x.applyAllowed()
	x.edit("fix", image("c"))
	input := x.input()
	_, i, e := x.view()
	open := e.AbandonedOpen()
	if len(open) != 1 {
		t.Fatal("not taken over", e.ActiveOperation(), open)
	}
	x.applyAllowed()
	stage, _ := e.Stage(open[0])
	generation := stage.Abandoned.Result.Generation
	lost := func(id string) state.Result {
		t.Helper()
		_, i, _ = x.view()
		r := AppProgress{Schema: 1, Cluster: f.p.Cluster, Reporter: [32]byte(x.key().Public().(ed25519.PublicKey)), Tenant: "tenant", App: app, Operation: "fix", Action: "abandoned-gone", Key: open[0], Expected: i.Revision(), RootRevision: f.s.Object(AppsKey).Revision, Epoch: f.s.ModuleEpoch(), At: x.at, RequestID: id, Abandoned: &AppAbandonedGone{Generation: generation}}
		r.Signature = ed25519.Sign(x.key(), AppProgressBytes(r))
		cmd, err := r.Command()
		if err != nil {
			t.Fatal(err)
		}
		return x.apply(cmd)
	}
	x.node = f.node
	// The owner is still a member (it may only be unreachable): a report
	// without its signature is refused.
	if result := lost("member"); result.Code == state.Applied {
		t.Fatal("let go while the owner is a member")
	}
	retireForTest(t, f, "node-b")
	start, err := state.Encode(f.s)
	if err != nil {
		t.Fatal(err)
	}
	x.start, x.commands = start, nil
	plan, err := f.p.PlanNodeCleanup(f.s, f.session, 2, NodeCleanupQuery{Node: "node-b"})
	if err != nil || !plan.Valid() {
		t.Fatal("plan", plan, err)
	}
	x.change("cleanup-b", NodeCleanupAction, plan.Expected, NodeCleanupChange{Node: "node-b", Key: plan.Key})
	if down {
		x.cluster = buildinfo.MustFeatures(buildinfo.AppSurgeDownV1)
		x.down("stop")
	}
	if result := lost("removed"); result.Code != state.Applied {
		t.Fatal("abandoned-gone of a removed node refused", result, plan.Items)
	}
	a, _, e := x.view()
	if len(e.AbandonedOpen()) != 0 {
		t.Fatal("still open")
	}
	if _, ok := a.Binding(deployment.ObjectRef{Key: open[0], Generation: generation, Revision: stage.Abandoned.Result.Revision}); ok {
		t.Fatal("the abandoned binding is still held")
	}
	if down {
		_, i, _ = x.view()
		retirement, _ := i.Retirement()
		for _, target := range retirement.Targets {
			if target.Superseded && target.Original.Step.Kind == "task" && !target.Closed {
				x.report("retire-abandoned", target.Original.Step.Key, &AppRetirementProgress{}, nil)
			}
		}
		plan, err = f.p.PlanNodeCleanup(f.s, f.session, 2, NodeCleanupQuery{Node: "node-b"})
		if err != nil || !plan.Valid() {
			t.Fatal("second plan", plan, err)
		}
		x.change("cleanup-b-new", NodeCleanupAction, plan.Expected, NodeCleanupChange{Node: "node-b", Key: plan.Key})
		x.closeAbandonedOriginals()
		if _, i, _ = x.view(); func() bool { _, open := i.Retirement(); return open }() {
			t.Fatal("still retiring")
		}
		web := input.Services["web"]
		web.Sfc.Node = "node-a"
		input.Services["web"] = web
		x.deploy("again", input)
	}
	x.replay()
}

// abandonedGone is the owner's report that the generation a takeover left
// behind at key is gone, with its binding released first.
func (x *appScenario) abandonedGone(operation, key string) AppProgress {
	x.t.Helper()
	_, i, e := x.view()
	stage, _ := e.Stage(key)
	generation := stage.Abandoned.Result.Generation
	claim, ok := i.AbandonedClaim(deployment.ObjectRef{Key: key, Generation: generation, Revision: stage.Abandoned.Result.Revision})
	if !ok {
		x.t.Fatal("no abandoned claim", key)
	}
	if stage.Abandoned.Step.Kind == "task" {
		x.releaseBinding(claim)
		_, i, _ = x.view()
	}
	gone := ed25519.Sign(x.key(), schema.GoneBytes(x.f.p.Cluster, key, generation, []byte(stage.Abandoned.Command.Value)))
	r := AppProgress{Schema: 1, Cluster: x.f.p.Cluster, Reporter: [32]byte(x.key().Public().(ed25519.PublicKey)), Tenant: "tenant", App: x.app, Operation: operation, Action: "abandoned-gone", Key: key, Expected: i.Revision(), RootRevision: x.f.s.Object(AppsKey).Revision, Epoch: x.f.s.ModuleEpoch(), At: x.at, RequestID: fmt.Sprintf("gone-%d", x.f.s.Index()), Abandoned: &AppAbandonedGone{Generation: generation, Gone: gone}}
	r.Signature = ed25519.Sign(x.key(), AppProgressBytes(r))
	cmd, err := r.Command()
	if err != nil {
		x.t.Fatal(err)
	}
	if result := x.apply(cmd); result.Code != state.Applied {
		x.t.Fatal("abandoned-gone refused", result)
	}
	return r
}

// A down while the abandoned generation is still closing: the app stays
// stopping until the owner reports it gone, and the name deploys again after.
func TestAppScenarioDownDuringATakeover(t *testing.T) {
	f, app := beginImageReplacement(t)
	x := newAppScenario(t, f, app)
	x.features = []buildinfo.Feature{buildinfo.AppDeploymentTakeoverV1}
	x.cluster = buildinfo.MustFeatures(buildinfo.AppSurgeDownV1)
	x.applyAllowed()
	x.change("mark", "begin-app-upload", 0, AppUploadBegin{Tenant: "tenant", App: x.app, Deployment: "deploy", ID: "mark", Length: 1, Digest: sha256.Sum256([]byte("m"))})
	x.edit("fix", func(c *deployment.Compose) {
		web := c.Services["web"]
		web.Image = strings.ReplaceAll(web.Image, strings.Repeat("b", 64), strings.Repeat("c", 64))
		c.Services["web"] = web
	})
	x.applyAllowed()
	input := x.input()
	_, _, e := x.view()
	open := e.AbandonedOpen()
	if len(open) == 0 {
		t.Fatal("not taken over")
	}
	x.down("stop")
	// The operation the report names while the app is stopping.
	_, _, e = x.view()
	for _, key := range open {
		x.abandonedGone(e.ActiveOperation(), key)
		_, _, e = x.view()
	}
	x.finishDown()
	x.gone(app)
	x.deploy("again", input)
	x.applyAllowed()
	x.replay()
}

// A tenant with no room to spare can still take a stuck deploy over: the new
// generation takes the place of the abandoned one, never both.
func TestAppScenarioTakeoverWithAFullQuota(t *testing.T) {
	f, app := beginImageReplacement(t)
	x := newAppScenario(t, f, app)
	x.features = []buildinfo.Feature{buildinfo.AppDeploymentTakeoverV1}
	image := func(digit string) func(*deployment.Compose) {
		return func(c *deployment.Compose) {
			web := c.Services["web"]
			web.Image = web.Image[:len(web.Image)-64] + strings.Repeat(digit, 64)
			c.Services["web"] = web
		}
	}
	x.applyAllowed()
	x.edit("fix", image("c"))
	x.applyAllowed()
	_, _, e := x.view()
	for _, key := range e.AbandonedOpen() {
		x.abandonedGone("fix", key)
	}
	// Shrink the tenant's node quota to the least the state accepts.
	try := 0
	set := func(change func(*workload.Resources)) bool {
		try++
		resources, err := x.f.p.Resources(x.f.s)
		if err != nil {
			t.Fatal(err)
		}
		limit, _ := resources.Quotas.Limit("tenant", "node-a")
		expected := limit.Revision
		limit.Revision = 0
		change(&limit.Capacity)
		raw, err := ChangeBytes("set-node-quota", "admin", expected, limit)
		if err != nil {
			t.Fatal(err)
		}
		var c Change
		_ = json.Unmarshal(raw, &c)
		op := UserOperation{Schema: 1, Session: x.f.session, At: 2, Epoch: x.f.s.ModuleEpoch(), RequestID: fmt.Sprintf("quota-%d", try), RootRevision: x.f.s.Object(CommandKey("set-node-quota")).Revision, Change: c}
		op.Signature = ed25519.Sign(x.f.admin, OperationBytes(op))
		cmd, err := op.SignedCommand()
		if err != nil {
			t.Fatal(err)
		}
		return x.apply(cmd).Code == state.Applied
	}
	least := func(field func(*workload.Resources) *uint64) {
		resources, _ := x.f.p.Resources(x.f.s)
		limit, _ := resources.Quotas.Limit("tenant", "node-a")
		low, high := uint64(0), *field(&limit.Capacity)
		for low+1 < high {
			mid := low + (high-low)/2
			if set(func(r *workload.Resources) { *field(r) = mid }) {
				high = mid
			} else {
				low = mid
			}
		}
		t.Log("least", high)
	}
	least(func(r *workload.Resources) *uint64 { return &r.Memory })
	least(func(r *workload.Resources) *uint64 { return &r.CPU })
	x.edit("again", image("d"))
	x.applyAllowed()
	if _, _, e = x.view(); e.ActiveOperation() != "again" {
		t.Fatal("not taken over", e.ActiveOperation())
	}
	x.replay()
}

// A down that comes before the new generation was sent, while the object
// still holds the abandoned one, retires both generations.
func TestAppScenarioDownBeforeATakeoverSends(t *testing.T) {
	f, app := beginImageReplacement(t)
	x := newAppScenario(t, f, app)
	x.features = []buildinfo.Feature{buildinfo.AppDeploymentTakeoverV1}
	x.cluster = buildinfo.MustFeatures(buildinfo.AppSurgeDownV1)
	x.applyAllowed()
	x.edit("fix", func(c *deployment.Compose) {
		web := c.Services["web"]
		web.Image = strings.ReplaceAll(web.Image, strings.Repeat("b", 64), strings.Repeat("c", 64))
		c.Services["web"] = web
	})
	input := x.input()
	x.down("stop")
	x.finishDown()
	x.gone(app)
	x.deploy("again", input)
	x.applyAllowed()
	x.replay()
}

// sfcli sends the file without a project name. The plan of a corrected file is
// the one begin-app takes over with, and its diff is one an sfcli of the
// release before reads, naming the cancelled deploy where it prints changes.
func TestTakeoverPlanAndDiffOfAFileWithoutProject(t *testing.T) {
	f, app := beginImageReplacement(t)
	x := newAppScenario(t, f, app)
	x.features = []buildinfo.Feature{buildinfo.AppDeploymentTakeoverV1}
	x.applyAllowed()
	input := x.input()
	web := input.Services["web"]
	web.Image = strings.ReplaceAll(web.Image, strings.Repeat("b", 64), strings.Repeat("c", 64))
	input.Services["web"] = web
	input.Name = app
	document, err := yaml.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	request := AppPlanRequest{Document: document, Deployment: "deploy", Diff: true}
	options := AppPlanOptions{Takeover: true}
	raw, err := x.f.p.AppPlanArtifactWith(x.f.s, x.f.session, 2, "tenant", request, options)
	if err != nil {
		t.Fatal(err)
	}
	// The fields of AppDiff in 0.1.2.57.
	var old struct {
		Schema                          uint8
		Tenant, App, Deployment         string
		RootRevision, InventoryRevision uint64
		Plan                            [32]byte
		Changes                         []deployment.Change
		SecretEnvRequiresNewGeneration  []string
		Replacement                     *deployment.ReplacementPlan
		IgnoredAutomationRoutes         []string
		WaitingHosts                    []string
		IngressSlots                    []AppIngressSlotChange
	}
	strict := json.NewDecoder(bytes.NewReader(raw))
	strict.DisallowUnknownFields()
	if err = strict.Decode(&old); err != nil {
		t.Fatal(err)
	}
	_, _, e := x.view()
	named := slices.ContainsFunc(old.Changes, func(c deployment.Change) bool {
		return strings.Contains(c.Reason, "cancels the unfinished deploy "+e.ActiveOperation())
	})
	if !named || old.Replacement == nil || old.Replacement.BlockedCode != "" {
		t.Fatalf("diff %+v replacement %+v", old.Changes, old.Replacement)
	}
	request.Diff = false
	if raw, err = x.f.p.AppPlanArtifactWith(x.f.s, x.f.session, 2, "tenant", request, options); err != nil {
		t.Fatal(err)
	}
	x.begin("fix", raw)
	if _, _, e = x.view(); e.ActiveOperation() != "fix" {
		t.Fatal("not taken over", e.ActiveOperation())
	}
	x.replay()
}

// A step of the deploy that took over also ends when the answer to its
// command was lost: the command is sent again and its refusal collected.
func TestAppScenarioLostAnswerInATakeover(t *testing.T) {
	f, app := beginImageReplacement(t)
	x := newAppScenario(t, f, app)
	x.features = []buildinfo.Feature{buildinfo.AppDeploymentTakeoverV1}
	x.applyAllowed()
	x.change("mark", "begin-app-upload", 0, AppUploadBegin{Tenant: "tenant", App: x.app, Deployment: "deploy", ID: "mark", Length: 1, Digest: sha256.Sum256([]byte("m"))})
	x.edit("fix", func(c *deployment.Compose) {
		web := c.Services["web"]
		web.Image = strings.ReplaceAll(web.Image, strings.Repeat("b", 64), strings.Repeat("c", 64))
		c.Services["web"] = web
	})
	for x.applyAllowedExcept("task") {
	}
	_, _, e := x.view()
	key := ""
	for _, step := range e.Steps() {
		if s, _ := e.Stage(step.Key); step.Kind == "task" && s.Result == nil && e.ReplacementAllows(step.Key) {
			key = step.Key
			break
		}
	}
	if e.ActiveOperation() != "fix" || key == "" {
		t.Fatal("no step of the takeover", e.ActiveOperation(), key)
	}
	x.report("prepare", key, nil, nil)
	x.report("send", key, nil, nil)
	_, _, e = x.view()
	stage, _ := e.Stage(key)
	command := *stage.Command
	x.report("unknown", key, nil, nil)
	x.report("replay", key, nil, nil)
	x.report("send", key, nil, nil)
	validate := func(state.State, state.State, state.Command) error { return errors.New("refused") }
	s, result, err := state.ApplyTransactional(x.f.s, x.f.s.Index()+1, command, validate, x.f.p.Reduce, x.f.p.AdmitModule, x.f.p.AdmitAppMutation, x.f.p.AdmitAppPatch)
	if err != nil || result.Code == state.Applied {
		t.Fatal("fixture: the resent command", result, err)
	}
	x.f.s = s
	x.reportRefused("collect", key, nil, nil, &result.Code)
	_, _, e = x.view()
	if stage, _ = e.Stage(key); stage.Result == nil || len(e.UnknownSteps()) != 0 {
		t.Fatal("the stage did not end", stage.Result, e.Status())
	}
}
