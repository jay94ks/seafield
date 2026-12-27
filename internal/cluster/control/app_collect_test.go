// SPDX-License-Identifier: Apache-2.0

package control

import (
	"crypto/ed25519"
	"fmt"
	"strings"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

// A stage closes from the object its command wrote, with no result from the
// owner; a refusal is taken only for a command that wrote nothing.
func TestCollectReadsTheRecord(t *testing.T) {
	for _, applied := range []bool{true, false} {
		t.Run(fmt.Sprintf("applied=%t", applied), func(t *testing.T) { collectReadsTheRecord(t, applied) })
	}
}

func collectReadsTheRecord(t *testing.T, applied bool) {
	f := managedDNSTaskCoreFixture(t)
	d := AppAdoptionData{Tenant: "tenant", App: "kept", Document: adoptAppDocument("kept")}
	f.apply("adopt", AdoptAppAction, 0, uploadAppItem(t, f, "item", d), state.Applied)
	deployAdopted(t, f, "kept", d.Document, "up", state.Applied)
	run := newAppRun(t, f, map[string]ed25519.PrivateKey{"node-a": f.node}, "kept")
	run.resolveImages()

	// send takes the first step that can be sent to its dispatched command.
	send := func() (deployment.Step, state.Command) {
		t.Helper()
		_, e := run.execution()
		for _, step := range e.Steps() {
			if stage, _ := e.Stage(step.Key); stage.Command != nil {
				continue
			}
			if run.progress(step, "prepare", nil).Code != state.Applied || run.progress(step, "send", nil).Code != state.Applied {
				continue
			}
			_, e = run.execution()
			stage, _ := e.Stage(step.Key)
			return step, *stage.Command
		}
		t.Fatal("no step to send")
		return deployment.Step{}, state.Command{}
	}
	refused := func(step deployment.Step, code state.Code) state.Result {
		t.Helper()
		apps, e := run.execution()
		i, _ := apps.Inventory("tenant", "kept")
		run.seq++
		p := AppProgress{Schema: 1, Cluster: f.p.Cluster, Reporter: [32]byte(f.node.Public().(ed25519.PublicKey)), Tenant: "tenant", App: "kept", Operation: e.ActiveOperation(), Key: step.Key, Action: "collect", Refused: &code, Expected: i.Revision(), At: 1 << 40, Epoch: f.s.ModuleEpoch(), RootRevision: f.s.Object(AppsKey).Revision, RequestID: fmt.Sprintf("refused-%d", run.seq), GatewayConsumers: true, FollowedAbsent: true, InputsCarry: true, Stage: f.p.StageDigest(f.s, "tenant", "kept", step.Key)}
		p.Signature = ed25519.Sign(f.node, AppProgressBytes(p))
		cmd, err := p.Command()
		if err != nil {
			t.Fatal(err)
		}
		var result state.Result
		f.s, result, err = state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	stageOf := func(step deployment.Step) deployment.StageRecord {
		_, e := run.execution()
		s, _ := e.Stage(step.Key)
		return s
	}

	step, command := send()
	if applied {
		// The reply was lost: a claim of refusal is not taken, and the plain
		// collect of a restarted owner closes the stage as applied.
		var result state.Result
		var err error
		f.s, result, err = state.ApplyTransactional(f.s, f.s.Index()+1, command, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
		if err != nil || result.Code != state.Applied {
			t.Fatal(result, err)
		}
		if r := refused(step, state.ConditionFailed); r.Code == state.Applied {
			t.Fatal("a refusal of an applied command was taken")
		}
		if r := run.progress(step, "collect", nil); r.Code != state.Applied {
			t.Fatal(r)
		}
		if got := stageOf(step).Result; got == nil || got.Code != state.Applied || got.Revision != f.s.Object(command.Key).Revision {
			t.Fatalf("closed as %+v", got)
		}
		return
	}
	// Not applied: nothing to collect without the owner's answer.
	if r := run.progress(step, "collect", nil); r.Code == state.Applied {
		t.Fatal("collected a command that wrote nothing")
	}
	if r := refused(step, state.ConditionFailed); r.Code != state.Applied {
		t.Fatal(r)
	}
	if got := stageOf(step).Result; got == nil || got.Code != state.ConditionFailed {
		t.Fatalf("closed as %+v", got)
	}
}

var ownerCheckDocument = []byte("name: kept\nservices:\n web:\n  image: docker.io/library/php@sha256:" + strings.Repeat("a", 64) + "\n  cpus: '0.1'\n  mem_limit: 16m\n  networks: {lan: {}}\n  x-sfc: {node: node-a}\nnetworks:\n lan: {external: true, name: plain}\n")

// A refusal is the reporter's word, so it is taken only from the owner of the
// stage: another voting member's signature does not close it.
func TestRefusalOnlyFromTheStageOwner(t *testing.T) {
	f, keys := newClusterNodes(t, 2)
	features, opts := productionFeatures(t, f)
	tunNetwork(t, f, "plain", clusterNodeNames(2))
	run := newAppRun(t, f, keys, "kept")
	run.begin(ownerCheckDocument, features, opts)
	run.resolveImages()
	var step deployment.Step
	_, e := run.execution()
	for _, candidate := range e.Steps() {
		if candidate.Owner == ([32]byte{}) || run.progress(candidate, "prepare", nil).Code != state.Applied || run.progress(candidate, "send", nil).Code != state.Applied {
			continue
		}
		step = candidate
		break
	}
	if step.Key == "" {
		t.Fatal("no step to send", run.stuck)
	}
	owner := run.keys[step.Owner]
	var other ed25519.PrivateKey
	for _, key := range keys {
		if !key.Equal(owner) {
			other = key
		}
	}
	report := func(key ed25519.PrivateKey) state.Result {
		t.Helper()
		apps, e := run.execution()
		i, _ := apps.Inventory("tenant", "kept")
		run.seq++
		code := state.ConditionFailed
		p := AppProgress{Schema: 1, Cluster: f.p.Cluster, Reporter: [32]byte(key.Public().(ed25519.PublicKey)), Tenant: "tenant", App: "kept", Operation: e.ActiveOperation(), Key: step.Key, Action: "collect", Refused: &code, Expected: i.Revision(), At: 1 << 40, Epoch: f.s.ModuleEpoch(), RootRevision: f.s.Object(AppsKey).Revision, RequestID: fmt.Sprintf("refused-%d", run.seq), GatewayConsumers: true, FollowedAbsent: true, InputsCarry: true, Stage: f.p.StageDigest(f.s, "tenant", "kept", step.Key)}
		p.Signature = ed25519.Sign(key, AppProgressBytes(p))
		cmd, err := p.Command()
		if err != nil {
			t.Fatal(err)
		}
		var result state.Result
		f.s, result, err = state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	if r := report(other); r.Code == state.Applied || r.Reason != "a refusal is taken only from the stage's owner" {
		t.Fatal(r)
	}
	if r := report(owner); r.Code != state.Applied {
		t.Fatal(r)
	}
	_, e = run.execution()
	if stage, _ := e.Stage(step.Key); stage.Result == nil || stage.Result.Code != state.ConditionFailed {
		t.Fatalf("closed as %+v", stage.Result)
	}
}

// A removal the server refused is made again once; the same code twice stops
// the retirement, and another down-app makes the command again.
func TestRefusedRemovalIsReArmedByAnotherDown(t *testing.T) {
	f := managedDNSTaskCoreFixture(t)
	d := AppAdoptionData{Tenant: "tenant", App: "kept", Document: adoptAppDocument("kept")}
	f.apply("adopt", AdoptAppAction, 0, uploadAppItem(t, f, "item", d), state.Applied)
	deployAdopted(t, f, "kept", d.Document, "up", state.Applied)
	run := newAppRun(t, f, map[string]ed25519.PrivateKey{"node-a": f.node}, "kept")
	run.resolveImages()
	if !run.drive() {
		t.Fatal(run.stuck)
	}
	inventory := func() deployment.Inventory {
		apps, _ := run.execution()
		i, _ := apps.Inventory("tenant", "kept")
		return i
	}
	f.apply("down", "down-app", inventory().Revision(), AppDown{Tenant: "tenant", App: "kept", Operation: "stop"}, state.Applied)

	report := func(key, action string, code *state.Code) state.Result {
		t.Helper()
		i := inventory()
		retirement, _ := i.Retirement()
		run.seq++
		p := AppProgress{Schema: 1, Cluster: f.p.Cluster, Reporter: [32]byte(f.node.Public().(ed25519.PublicKey)), Tenant: "tenant", App: "kept", Operation: retirement.ID, Key: key, Action: action, Refused: code, Retire: &AppRetirementProgress{Phase: "drain"}, Expected: i.Revision(), At: 1 << 40, Epoch: f.s.ModuleEpoch(), RootRevision: f.s.Object(AppsKey).Revision, RequestID: fmt.Sprintf("retire-%d", run.seq), GatewayConsumers: true, FollowedAbsent: true, InputsCarry: true}
		p.Signature = ed25519.Sign(f.node, AppProgressBytes(p))
		cmd, err := p.Command()
		if err != nil {
			t.Fatal(err)
		}
		var result state.Result
		f.s, result, err = state.ApplyTransactional(f.s, f.s.Index()+1, cmd, f.p.ValidateManaged, f.p.Reduce, f.p.AdmitModule, f.p.AdmitAppMutation, f.p.AdmitAppPatch)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	key := ""
	retirement, ok := inventory().Retirement()
	if !ok {
		t.Fatal("no retirement")
	}
	for _, target := range retirement.Targets {
		if target.Drain != nil && report(target.Original.Step.Key, "retire-send", nil).Code == state.Applied {
			key = target.Original.Step.Key
			break
		}
	}
	if key == "" {
		t.Fatal("no removal can be sent")
	}
	code := state.ConditionFailed
	if r := report(key, "retire-collect", &code); r.Code != state.Applied {
		t.Fatal(r)
	}
	if m, _ := inventory().Removal(key, "drain"); m.Result != nil || m.Attempt != 1 {
		t.Fatalf("not made again: %+v", m)
	}
	if r := report(key, "retire-send", nil); r.Code != state.Applied {
		t.Fatal(r)
	}
	if r := report(key, "retire-collect", &code); r.Code != state.Applied {
		t.Fatal(r)
	}
	if !inventory().Refused() {
		t.Fatal("the same code twice did not stop the retirement")
	}
	f.apply("down-again", "down-app", inventory().Revision(), AppDown{Tenant: "tenant", App: "kept", Operation: "stop-again"}, state.Applied)
	if m, _ := inventory().Removal(key, "drain"); inventory().Refused() || m.Result != nil || m.Attempt != 2 {
		t.Fatalf("not armed again: %+v", m)
	}
	if r := report(key, "retire-send", nil); r.Code != state.Applied {
		t.Fatal(r)
	}
}
