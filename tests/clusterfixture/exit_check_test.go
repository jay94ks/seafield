// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/observability"
	"github.com/jay94ks/seafield/internal/sfcp"
	"github.com/jay94ks/seafield/internal/userauth"
	checker "github.com/jay94ks/seafield/internal/workload/lifecycle"
)

// An exit check decides what becomes of a container that ended with code 1:
// while it says wait the container is left alone, over a restart of sfcd too,
// and starts when it says ready; when it says stop the container stays ended.
func TestExitCheckDecidesTheStartAfterAnEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("starts real sfcd nodes")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	t.Cleanup(cancel)
	p := newProd(t, ctx)
	p.c.Change(0, "shop-lifecycle", "set-lifecycle-policy", 0, checker.TenantPolicy{Tenant: "shop", Enabled: true, SourceBytes: checker.MaxScriptBytes,
		Execution: checker.ExecutionPolicy{MaxConcurrent: 2, TimeoutMS: 5000, MemoryBytes: 32 << 20, OutputBytes: 4096, ProbeBytes: 4096, Capabilities: []string{"exit-connect"}}})
	client, admin := p.c.AdminSession()
	// The scripts are stored as the command line stores them, before the plan.
	want := shape{Image: "b", Extra: true, ExitChecks: true}
	home := t.TempDir()
	up, unix := client, p.c.Peer(1) // a server of the tenant
	unix.Endpoint = "unix://" + p.c.Nodes[1].Socket
	unix.ID = p.c.Nodes[1].ID
	up.Peers = []sfcp.Peer{unix, p.c.Peer(0)} // Peer(0) issued the session
	// Scripts are uploaded over the server's local socket.
	mesh, err := sfcp.NewTransport(up.Self, p.c.ID, func(k sfcp.Identity) (sfcp.Peer, bool) { return unix, k == unix.Policy.Key })
	if err != nil {
		t.Fatal(err)
	}
	up.Mesh = mesh
	t.Cleanup(func() { _ = mesh.Close() })
	stored, err := userauth.StageComposeSources(home, up, admin, "scripts", "shop", "web", "prod", "", unix, []byte(p.document(want)))
	if err != nil {
		t.Fatal(err)
	}
	p.sources = map[string]checker.SourceFact{}
	for _, alias := range stored.Aliases() {
		intent, err := userauth.StageComposeCheckerSource(home, up, admin, stored, alias)
		if err != nil {
			t.Fatal(err)
		}
		d, data, err := stored.Source(alias)
		if err != nil {
			t.Fatal(err)
		}
		if p.sources[alias], err = up.WithCheckerUpload(intent).StageCheckerSource(ctx, unix, admin, d, data); err != nil {
			t.Fatal(alias, err)
		}
	}
	if got := p.deploy("first", want, 4*time.Minute); got != "first Succeeded" {
		t.Fatal(got)
	}
	node := p.c.Nodes[2]
	only := func(n int, service string) string {
		ids := p.c.Nodes[n].Engine.Containers(map[string]string{"org.sfc.key": "workload/task/shop/web/" + service})
		if len(ids) != 1 {
			t.Fatal(service, ids)
		}
		return ids[0]
	}
	shell, extra, server := only(2, "shell"), only(2, "extra"), only(1, "server")
	row := func(service string) (observability.StartTry, bool) {
		page, err := client.AppPage(ctx, p.c.Peer(0), admin, "shop", "")
		if err != nil {
			t.Fatal(err)
		}
		for _, app := range page.Items {
			if i := slices.IndexFunc(app.StartTries, func(s observability.StartTry) bool { return strings.HasSuffix(s.Task, "/"+service) }); i >= 0 {
				return app.StartTries[i], true
			}
		}
		return observability.StartTry{}, false
	}
	until := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(90 * time.Second); !ok(); time.Sleep(time.Second) {
			if time.Now().After(deadline) {
				got, _ := row("shell")
				t.Fatalf("%s shell=%+v", what, got)
			}
		}
	}
	waits := func() bool {
		got, ok := row("shell")
		return ok && got.WaitingSince != 0 && got.Unanswered == "web/server"
	}

	// The server ends with code 0: nothing starts it again.
	if err := p.c.Nodes[1].Engine.Exit(server, 0); err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	if stop := p.serving[server]; stop != nil {
		stop()
		delete(p.serving, server)
	}
	p.mu.Unlock()
	time.Sleep(10 * time.Second) // the exit is observed
	for _, id := range []string{shell, extra} {
		if err := node.Engine.Exit(id, 1); err != nil {
			t.Fatal(err)
		}
	}
	until("the check does not say wait", waits)
	until("the check that says stop is not shown", func() bool {
		got, ok := row("extra")
		return ok && got.Stopped
	})
	if err := p.c.RestartDaemon(2); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Second)
	if running := node.Engine.Running(); slices.Contains(running, shell) || slices.Contains(running, extra) {
		t.Fatal("started while the check says wait or stop", running)
	}
	until("the wait is not kept over a restart of sfcd", waits)

	var task string
	if got, ok := row("shell"); ok {
		task = got.Task
	}
	target := strings.TrimSuffix(task, "/shell") + "/server"
	selection := containerops.Selection{App: "web", Service: "server", Instance: target}
	plan, err := p.c.Policy.PlanTaskRestart(p.c.State(), admin, time.Now().Unix(), "shop", selection, true)
	if err != nil {
		t.Fatal(err)
	}
	q := control.TaskRestartChange{Tenant: "shop", App: "web", Operation: "server-again", Target: plan.Target}
	q.Selection.Service, q.Selection.Instance = "server", target
	if code, err := p.c.Try(0, q.Operation, "restart-task", plan.InventoryRevision, q); err != nil || code != state.Applied {
		t.Fatal(code, err)
	}
	until("not started once the check says ready", func() bool { return slices.Contains(node.Engine.Running(), shell) })
	if slices.Contains(node.Engine.Running(), extra) {
		t.Fatal("started although its check says stop")
	}
}
