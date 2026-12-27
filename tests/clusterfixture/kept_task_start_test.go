// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/containerops"
	"github.com/jay94ks/seafield/internal/engine"
	"github.com/jay94ks/seafield/internal/eventlog"
	"github.com/jay94ks/seafield/internal/observability"
)

// A deploy that changes one service keeps the containers of the others. When
// the engine stops those, they start again as the changed one does, after
// every stop, and restart-task works on them more than once.
func TestKeptTasksStartAgainAfterAnEngineStop(t *testing.T) {
	if testing.Short() {
		t.Skip("starts real sfcd nodes")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 14*time.Minute)
	t.Cleanup(cancel)
	p := newProd(t, ctx)
	for _, d := range []struct {
		id string
		s  shape
	}{{"first", shape{Image: "b"}}, {"shell-only", shape{Image: "b", ShellImage: "a"}}} {
		if got := p.deploy(d.id, d.s, 4*time.Minute); got != d.id+" Succeeded" {
			t.Fatal(got)
		}
	}
	n := p.c.Nodes[1]
	key := func(id string) string { return n.Engine.Label(id, "org.sfc.key") }
	var ids []string
	for _, id := range n.Engine.Running() {
		if strings.HasPrefix(key(id), "workload/task/shop/") {
			ids = append(ids, id)
		}
	}
	if len(ids) < 2 {
		t.Fatal("containers on the node", ids)
	}
	running := func(when string) {
		t.Helper()
		for deadline := time.Now().Add(time.Minute); ; time.Sleep(200 * time.Millisecond) {
			run := n.Engine.Running()
			i := slices.IndexFunc(ids, func(id string) bool { return !slices.Contains(run, id) })
			if i < 0 {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal(when, ": still stopped: ", key(ids[i]))
			}
		}
	}
	exit := func(ids []string) {
		t.Helper()
		for _, id := range ids {
			if err := n.Engine.Exit(id, 255); err != nil {
				t.Fatal(err)
			}
		}
	}
	for round := range 2 {
		exit(ids)
		if err := engine.WriteStoppedList(n.Config.Node.StateDir, ids); err != nil {
			t.Fatal(err)
		}
		if err := p.c.RestartDaemon(1); err != nil {
			t.Fatal(err)
		}
		running(fmt.Sprint("engine stop ", round))
		time.Sleep(10 * time.Second) // the new start is observed
	}
	for round := range 2 {
		exit(ids[:1])
		time.Sleep(10 * time.Second)
		if slices.Contains(n.Engine.Running(), ids[0]) {
			t.Fatal("a container that ended on its own was started again")
		}
		_, admin := p.c.AdminSession()
		task := key(ids[0])
		selection := containerops.Selection{App: "web", Service: strings.Split(task, "/")[4], Instance: task}
		plan, err := p.c.Policy.PlanTaskRestart(p.c.State(), admin, time.Now().Unix(), "shop", selection, true)
		if err != nil {
			t.Fatal(err)
		}
		q := control.TaskRestartChange{Tenant: "shop", App: "web", Operation: fmt.Sprint("restart-", round), Target: plan.Target}
		q.Selection.Service, q.Selection.Instance = selection.Service, task
		if code, err := p.c.Try(0, q.Operation, "restart-task", plan.InventoryRevision, q); err != nil || code != state.Applied {
			t.Fatal(code, err)
		}
		running(q.Operation)
		time.Sleep(10 * time.Second)
	}

	// One service ends with code 1 at every start: after the engine stopped
	// it, it is started three times, handed over once and left alone. sfcd
	// restarts between the tries and keeps the count.
	failing := ids[0]
	n.startTry = 20 * time.Second
	exit(ids[:1])
	if err := engine.WriteStoppedList(n.Config.Node.StateDir, ids[:1]); err != nil {
		t.Fatal(err)
	}
	if err := p.c.RestartDaemon(1); err != nil {
		t.Fatal(err)
	}
	starts := 0
	// The window is three intervals; one more shows nothing follows.
	for quiet := time.Now(); time.Since(quiet) < 90*time.Second; time.Sleep(500 * time.Millisecond) {
		if !slices.Contains(n.Engine.Running(), failing) {
			continue
		}
		starts++
		if starts > 3 {
			t.Fatal("started again after the hand-over")
		}
		time.Sleep(2 * time.Second) // the start is observed
		if err := n.Engine.Exit(failing, 1); err != nil {
			t.Fatal(err)
		}
		if starts == 1 {
			if err := p.c.RestartDaemon(1); err != nil {
				t.Fatal(err)
			}
		}
		quiet = time.Now()
	}
	if starts != 3 {
		t.Fatal("starts", starts)
	}
	client, admin := p.c.AdminSession()
	gaveUp := func() int {
		page, err := client.EventsPage(ctx, p.c.Peer(0), admin, eventlog.Query{Limit: 100, Kind: "task-start-gave-up"})
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, item := range page.Items {
			if item.Event.Kind == "task-start-gave-up" {
				count++
			}
		}
		return count
	}
	handedOver := func() bool {
		page, err := client.AppPage(ctx, p.c.Peer(0), admin, "shop", "")
		if err != nil {
			t.Fatal(err)
		}
		for _, app := range page.Items {
			if slices.ContainsFunc(app.StartTries, func(s observability.StartTry) bool { return s.HandedOver && s.Tries == 3 }) {
				return true
			}
		}
		return false
	}
	for deadline := time.Now().Add(time.Minute); gaveUp() == 0 || !handedOver(); time.Sleep(time.Second) {
		if time.Now().After(deadline) {
			t.Fatal("no hand-over: events", gaveUp(), "app show", handedOver())
		}
	}
	if got := gaveUp(); got != 1 {
		t.Fatal("task-start-gave-up events", got)
	}
}
