// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/eventlog"
	"github.com/jay94ks/seafield/internal/observability"
)

// A service with wait_for that ends with code 1 while what it waits for is
// down is left alone and says what it waits for. It starts once that serves
// again.
func TestAbnormalEndWaitsForTheServiceItNames(t *testing.T) {
	if testing.Short() {
		t.Skip("starts real sfcd nodes")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	t.Cleanup(cancel)
	p := newProd(t, ctx)
	if got := p.deploy("first", shape{Image: "b", ShellWaits: true}, 4*time.Minute); got != "first Succeeded" {
		t.Fatal(got)
	}
	type container struct {
		node     int
		id, task string
	}
	of := func(service string) (out []container) {
		for _, i := range []int{1, 2} {
			e := p.c.Nodes[i].Engine
			for _, id := range e.Running() {
				if task := e.Label(id, "org.sfc.key"); strings.HasPrefix(task, "workload/task/shop/web/"+service) {
					out = append(out, container{i, id, task})
				}
			}
		}
		return out
	}
	servers, shells := of("server"), of("shell")
	if len(servers) == 0 || len(shells) != 1 {
		t.Fatal(servers, shells)
	}
	shell := shells[0]
	engine := p.c.Nodes[shell.node].Engine
	client, admin := p.c.AdminSession()
	waiting := func() []string {
		page, err := client.AppPage(ctx, p.c.Peer(0), admin, "shop", "")
		if err != nil {
			t.Fatal(err)
		}
		for _, app := range page.Items {
			if i := slices.IndexFunc(app.StartTries, func(s observability.StartTry) bool { return s.WaitingSince != 0 }); i >= 0 {
				return app.StartTries[i].Waits
			}
		}
		return nil
	}
	events := func() (codes []string) {
		page, err := client.EventsPage(ctx, p.c.Peer(0), admin, eventlog.Query{Limit: 100, Kind: "task-start-waiting"})
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range page.Items {
			codes = append(codes, item.Event.Detail.Code)
		}
		slices.Sort(codes)
		return codes
	}
	until := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(90 * time.Second); !ok(); time.Sleep(time.Second) {
			if time.Now().After(deadline) {
				t.Fatal(what, " waiting=", waiting(), " events=", events())
			}
		}
	}

	// The server ends with code 0: nothing starts it again.
	for _, s := range servers {
		if err := p.c.Nodes[s.node].Engine.Exit(s.id, 0); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(10 * time.Second) // the exits are observed
	if err := engine.Exit(shell.id, 1); err != nil {
		t.Fatal(err)
	}
	until("shell does not say what it waits for", func() bool { return slices.Equal(waiting(), []string{"web/server"}) })
	time.Sleep(20 * time.Second)
	if slices.Contains(engine.Running(), shell.id) {
		t.Fatal("started while the server is down")
	}

	for n, s := range servers {
		selection := containerops.Selection{App: "web", Service: "server", Instance: s.task}
		plan, err := p.c.Policy.PlanTaskRestart(p.c.State(), admin, time.Now().Unix(), "shop", selection, true)
		if err != nil {
			t.Fatal(err)
		}
		q := control.TaskRestartChange{Tenant: "shop", App: "web", Operation: fmt.Sprint("server-", n), Target: plan.Target}
		q.Selection.Service, q.Selection.Instance = "server", s.task
		if code, err := p.c.Try(0, q.Operation, "restart-task", plan.InventoryRevision, q); err != nil || code != state.Applied {
			t.Fatal(code, err)
		}
		until("the server does not start", func() bool { return slices.Contains(p.c.Nodes[s.node].Engine.Running(), s.id) })
		// Its listener was in the namespace of the run that ended.
		p.mu.Lock()
		if stop := p.serving[s.id]; stop != nil {
			stop()
			delete(p.serving, s.id)
		}
		p.mu.Unlock()
	}
	until("shell is not started once the server serves", func() bool { return slices.Contains(engine.Running(), shell.id) })
	until("the wait is not recorded", func() bool { return slices.Equal(events(), []string{"START_WAITING", "START_WAIT_ENDED"}) })
	// The server's report that says so follows.
	until("app show still says it waits", func() bool { return waiting() == nil })
}

// deployApp applies an app beside web and waits for it to succeed.
func (p *prod) deployApp(app, document string) {
	t, c := p.t, p.c
	t.Helper()
	artifact := c.PlanApp(0, "shop", control.AppPlanRequest{Document: []byte(document), Deployment: "prod"})
	p.artifact = artifact // the plan whose approvals p.approve asks for
	c.Change(0, app+"-upload", "begin-app-upload", 0, control.AppUploadBegin{Tenant: "shop", App: app, Deployment: "prod", ID: app, Length: len(artifact), Digest: sha256.Sum256(artifact)})
	for i := 0; i*deployment.ArtifactPartBytes < len(artifact); i++ {
		end := min(len(artifact), (i+1)*deployment.ArtifactPartBytes)
		c.Change(0, fmt.Sprintf("%s-part-%03d", app, i), "put-app-part", uint64(i+1), control.AppUploadPart{Tenant: "shop", ID: app, Index: i, Data: artifact[i*deployment.ArtifactPartBytes : end]})
	}
	target := control.AppCreateTarget(c.ID, "shop", app, "prod")
	try := 0
	c.Wait(app+" accepted", func() bool {
		try++
		code, err := c.Try(0, fmt.Sprintf("%s-accept-%d", app, try), "begin-app", 0, control.AppBegin{Tenant: "shop", App: app, Deployment: "prod", Upload: app, Operation: app, Target: &target})
		return err == nil && code == state.Applied
	})
	c.Wait(app+" succeeded", func() bool {
		apps, err := c.Policy.Apps(c.State())
		if err != nil {
			t.Fatal(err)
		}
		return slices.ContainsFunc(apps.Records(), func(r control.AppView) bool {
			return r.App == app && r.Operation.Status == "Succeeded"
		})
	})
}

// wait_for names a service of another app on another server: the container
// that serves there counts while its app's deploy is stuck, and nothing
// counts once its server reports no more.
func TestWaitForAnotherAppsServiceOnAnotherServer(t *testing.T) {
	if testing.Short() {
		t.Skip("starts real sfcd nodes")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	t.Cleanup(cancel)
	p := newProd(t, ctx)
	if got := p.deploy("first", shape{Image: "b"}, 4*time.Minute); got != "first Succeeded" {
		t.Fatal(got)
	}
	worker := func(name string) string {
		return "  " + name + ":\n    image: " + imageRef("b") + "\n    cpus: 0.1\n    mem_limit: 16m\n    networks: {app: {}}\n    x-sfc: {node: \"" + prodIDs[2] + "\", wait_for: [{app: web, service: server}]}\n"
	}
	p.deployApp("side", "name: side\nservices:\n"+worker("first")+worker("second")+"networks:\n  app: {external: true, name: lan}\n")
	e := p.c.Nodes[2].Engine
	of := func(service string) string {
		ids := e.Containers(map[string]string{"org.sfc.key": "workload/task/shop/side/" + service})
		if len(ids) != 1 {
			t.Fatal(service, ids)
		}
		return ids[0]
	}
	first, second := of("first"), of("second")
	until := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(90 * time.Second); !ok(); time.Sleep(time.Second) {
			if time.Now().After(deadline) {
				t.Fatal(what)
			}
		}
	}
	// web's next deploy never finishes; the server that runs still serves.
	p.deploy("stuck", shape{Image: "c", Stuck: "server"}, 30*time.Second)
	if err := e.Exit(first, 1); err != nil {
		t.Fatal(err)
	}
	until("not started while the old server serves beside a stuck deploy", func() bool { return slices.Contains(e.Running(), first) })
	// The server's server reports no more: not known, so the start waits.
	if err := p.c.StopDaemon(1); err != nil {
		t.Fatal(err)
	}
	time.Sleep(40 * time.Second)
	if err := e.Exit(second, 1); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Second)
	if slices.Contains(e.Running(), second) {
		t.Fatal("started while the server of what it waits for is dead")
	}
	if err := p.c.StartDaemon(1); err != nil {
		t.Fatal(err)
	}
	until("not started once that server reports again", func() bool { return slices.Contains(e.Running(), second) })
}

// An engine stop in the middle of a deploy: a container whose wait_for names a
// service that deploy has not brought up yet starts anyway.
func TestEngineStopDuringADeployDoesNotWaitForIt(t *testing.T) {
	if testing.Short() {
		t.Skip("starts real sfcd nodes")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	t.Cleanup(cancel)
	p := newProd(t, ctx)
	waits := shape{Image: "b", ShellWaitsFor: "extra"}
	if got := p.deploy("first", waits, 4*time.Minute); got != "first Succeeded" {
		t.Fatal(got)
	}
	node := p.c.Nodes[2]
	shells := node.Engine.Containers(map[string]string{"org.sfc.key": "workload/task/shop/web/shell"})
	if len(shells) != 1 {
		t.Fatal(shells)
	}
	waits.Extra, waits.Stuck = true, "extra"
	p.deploy("second", waits, 30*time.Second)
	if err := node.Engine.Exit(shells[0], 143); err != nil {
		t.Fatal(err)
	}
	if err := engine.WriteStoppedList(node.Config.Node.StateDir, []string{shells[0]}); err != nil {
		t.Fatal(err)
	}
	if err := p.c.RestartDaemon(2); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(90 * time.Second); !slices.Contains(node.Engine.Running(), shells[0]); time.Sleep(time.Second) {
		if time.Now().After(deadline) {
			t.Fatal("the engine-stopped container waits for what the deploy has not brought up")
		}
	}
}
