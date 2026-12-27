// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"errors"
	"fmt"
	"testing"

	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
)

const progressiveCDBlock = "x-sfc:\n  cd: {repository: 'https://git.sfc.test/team/debug.git', branch: main, path: debug.yaml}\n"

func progressiveCDDoc() string {
	return fmt.Sprintf("services:\n  debug:\n    image: docker.io/library/php@sha256:%s\n    cpus: '0.1'\n    mem_limit: 16m\n    networks: {lan: {ipv4_address: 10.80.1.40, aliases: [debug]}}\n    x-sfc: {node: node-a}\nnetworks:\n  lan: {external: true, name: services}\n%s", string(bytes.Repeat([]byte{'a'}, 64)), progressiveCDBlock)
}

// A fixed progressive app keeps CD on the app path: the record with a
// Delivery is valid, the CD commands reach it, and a source update compiles
// again as the same progressive app. A temp one never carries CD.
func TestProgressiveAppCDOnlyWhenFixed(t *testing.T) {
	for _, lifetime := range []string{"fixed", "temp"} {
		f, scope := standaloneLogsFixture(t, lifetime, progressiveCDDoc())
		apps, err := f.p.Apps(f.s)
		if err != nil {
			t.Fatal(err)
		}
		key := appKey("tenant", scope)
		entry := apps.entries[key]
		e, _ := apps.Execution("tenant", scope)
		catalog, _ := f.p.Catalog(f.s)
		d, err := deployment.NewAcceptedDelivery(e.Blueprint(), entry.Inventory, catalog)
		if err != nil {
			t.Fatal(lifetime, "attach", err)
		}
		entry.Delivery = &d
		apps.entries[key] = entry
		writes, code := f.p.appsCheckpoint(f.s, apps)
		if code != state.Applied {
			t.Fatal(lifetime, code)
		}
		next, _, err := state.ApplyReduced(f.s, f.s.Index()+1, state.Command{Kind: state.Module, Actor: "anchor", Epoch: f.s.ModuleEpoch(), RequestID: "fixture-cd", Key: AppsKey, Expected: f.s.Object(AppsKey).Revision, Value: "fixture"}, nil, func(state.State, state.Command) (map[string][]byte, state.Code) { return writes, state.Applied })
		if err != nil {
			t.Fatal(err)
		}
		if lifetime == "temp" {
			if _, err := f.p.Apps(next); err == nil {
				t.Fatal("temp progressive app record with CD decoded as valid")
			}
			if apps.fixedProgressive("tenant", scope) {
				t.Fatal("temp counted as fixed")
			}
			continue
		}
		f.s = next
		apps, err = f.p.Apps(f.s)
		if err != nil || apps.entries[key].Delivery == nil || !apps.fixedProgressive("tenant", scope) {
			t.Fatal("fixed progressive CD lost", err)
		}
		// The CD reads take the scope like the CD actions; other app
		// reads still refuse it.
		if _, err := f.p.AppDeliveryHistory(f.s, f.session, 10, "tenant", AppCDReadRequest{App: scope}, ""); err != nil {
			t.Fatal("fixed progressive CD history", err)
		}
		if _, err := f.p.appSourceEntry(f.s, f.session, 10, "tenant", AppSourceSelection{App: scope}); err == nil {
			t.Fatal("app source read reached a progressive app by scope")
		}
		if !progressiveCDAction("cd-approve") || progressiveCDAction("down-app") || progressiveCDAction("put-app-local-services") {
			t.Fatal("progressive CD action set")
		}
		// Replan recompiles the same artifact: it must stay a progressive app.
		ctx, err := f.p.AppPlanning(f.s, "admin", "tenant")
		if err != nil {
			t.Fatal(err)
		}
		ctx.Project, ctx.Deployment = scope, "deploy"
		got := *apps.entries[key].Delivery
		replanned, err := got.Replan(got.Revision(), catalog, ctx)
		if err != nil {
			t.Fatal("replan progressive", err)
		}
		if id, ok := replanned.Candidate(); !ok || id == ([32]byte{}) {
			t.Fatal("no replanned candidate")
		}
	}
}

// A file with x-sfc.cd decides what happens to the services that left it: a
// request that says otherwise is refused with its own reason.
func TestPlanPruneFollowsTheGitPolicy(t *testing.T) {
	f := managedDNSTaskCoreFixture(t)
	q := AppPlanRequest{Document: []byte(progressiveCDDoc()), Project: "gitapp", Deployment: "deploy", Node: "node-a", Prune: true}
	_, err := f.p.AppPlanArtifactWith(f.s, f.session, 10, "tenant", q, AppPlanOptions{PruneRemoved: true})
	var input *deployment.InputError
	if !errors.As(err, &input) || input.Code != "PRUNE_SET_BY_GIT_POLICY" {
		t.Fatal("prune against the file's sync.prune", err)
	}
}
