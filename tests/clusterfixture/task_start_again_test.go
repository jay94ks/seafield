// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/netip"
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
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload"

	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"
)

// An app container that the engine stopped starts again after every stop, and
// a start that fails is tried again.
func TestAppContainerStartsAgainAfterEveryEngineStop(t *testing.T) {
	if testing.Short() {
		t.Skip("starts real sfcd nodes")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	t.Cleanup(cancel)
	ids := []string{"60e93a50684ef960", "75fbb68ec15068b4", "19a3a8746b2aa125"}
	two := ids[:2]
	c := NewIsolatedIDs(t, ctx, ids)
	c.Change(0, "shop", "create-tenant", 0, control.TenantID{ID: "shop"})
	catalog, err := c.Policy.Catalog(c.State())
	if err != nil {
		t.Fatal(err)
	}
	tenant, _ := catalog.Tenant("shop")
	c.Change(0, "shop-nodes", "set-nodes", tenant.Revision, control.NodeChangeTo("shop", tenant.AllowedNodes, two))
	for _, scope := range []string{"", "shop"} {
		for _, n := range two {
			c.Change(0, "quota-"+scope+n, "set-node-quota", 0, tenancy.NodeLimit{Tenant: scope, Node: n, Capacity: workload.Resources{CPU: 4e9, Memory: 1 << 30}, Networks: 2, MaxConsumers: 32, PacketQueuePackets: 64, PacketQueueBytes: 1 << 20})
		}
	}
	var lan []tenancy.TUNNode
	for i, n := range two {
		lan = append(lan, tenancy.TUNNode{Node: n, Pools: []tenancy.Subnet{{ID: "pool", Prefix: netip.MustParsePrefix(fmt.Sprintf("10.199.%d.0/24", i+1)), Gateway: netip.MustParseAddr(fmt.Sprintf("10.199.%d.1", i+1)), MTU: 1280}}})
	}
	resources, err := c.Policy.Resources(c.State())
	if err != nil {
		t.Fatal(err)
	}
	c.Change(0, "lan", "create-tun-network", resources.Networks.Revision(), tenancy.TUNDefinition{Tenant: "shop", Name: "lan", Members: lan})
	img := func(ch string) string {
		ref := "docker.io/library/nginx@sha256:" + strings.Repeat(ch, 64)
		var cfg dockerspec.DockerOCIImage
		cfg.Config.User, cfg.Config.Cmd = "10001:10001", []string{"/web", ch}
		for _, n := range c.Nodes {
			n.Engine.Publish(cfg, ref)
		}
		return ref
	}
	a := img("a")
	svc := func(name, image, extra string) string {
		return "  " + name + ":\n    image: " + image + "\n    cpus: 0.1\n    mem_limit: 16m\n    networks: {app: {}}\n    x-sfc: {node: \"" + two[1] + "\", ready: {http: /readyz, port: 8080}}\n" + extra
	}
	doc := func(image, others string) string {
		return "name: web\nservices:\n" + svc("worker", image, "") + others + "networks:\n  app: {external: true, name: lan}\n"
	}
	// The fake engine's containers answer once served; the service "shell"
	// never does, so the deploy that adds it stays stalled.
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		serving := map[string]func(){}
		for {
			select {
			case <-done:
				for _, stop := range serving {
					stop()
				}
				return
			case <-time.After(150 * time.Millisecond):
			}
			for _, n := range c.Nodes {
				run := map[string]bool{}
				for _, ref := range n.Engine.Running() {
					run[ref] = true
				}
				for _, name := range []string{"worker", "helper"} {
					for _, ref := range n.Engine.Containers(map[string]string{"org.sfc.key": "workload/task/shop/web/" + name}) {
						// A container that stopped listens again only when served again.
						if !run[ref] && serving[ref] != nil {
							serving[ref]()
							delete(serving, ref)
						}
						if serving[ref] != nil || !run[ref] {
							continue
						}
						if stop, err := n.Engine.Serve(ref, ":8080", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})); err == nil {
							serving[ref] = stop
						}
					}
				}
			}
		}
	}()
	t.Cleanup(func() { close(done); <-stopped })
	begin := func(id, document string) {
		artifact := c.PlanApp(0, "shop", control.AppPlanRequest{Document: []byte(document), Deployment: "prod"})
		c.Change(0, id+"-upload", "begin-app-upload", 0, control.AppUploadBegin{Tenant: "shop", App: "web", Deployment: "prod", ID: id, Length: len(artifact), Digest: sha256.Sum256(artifact)})
		for i := 0; i*deployment.ArtifactPartBytes < len(artifact); i++ {
			end := min(len(artifact), (i+1)*deployment.ArtifactPartBytes)
			c.Change(0, fmt.Sprintf("%s-part-%03d", id, i), "put-app-part", uint64(i+1), control.AppUploadPart{Tenant: "shop", ID: id, Index: i, Data: artifact[i*deployment.ArtifactPartBytes : end]})
		}
		request := control.AppBegin{Tenant: "shop", App: "web", Deployment: "prod", Upload: id, Operation: id}
		for try := 0; ; try++ {
			apps, err := c.Policy.Apps(c.State())
			if err != nil {
				t.Fatal(err)
			}
			expected := uint64(0)
			if r := apps.Records(); len(r) == 1 {
				expected, request.Target = r[0].Revision, nil
			} else {
				target := control.AppCreateTarget(c.ID, "shop", "web", "prod")
				request.Target = &target
			}
			code, err := c.Try(0, fmt.Sprintf("%s-accept-%d", id, try), "begin-app", expected, request)
			if err == nil && code == state.Applied {
				return
			}
			if try > 8 {
				t.Fatal(id, code, err)
			}
			time.Sleep(300 * time.Millisecond)
		}
	}
	record := func() control.AppView {
		apps, err := c.Policy.Apps(c.State())
		if err != nil || len(apps.Records()) != 1 {
			t.Fatal("apps", err)
		}
		return apps.Records()[0]
	}
	until := func(what string, limit time.Duration, ok func() bool) {
		for deadline := time.Now().Add(limit); !ok(); time.Sleep(200 * time.Millisecond) {
			if time.Now().After(deadline) {
				r := record()
				t.Fatalf("%s: operation %s %s", what, r.Operation.ID, r.Operation.Status)
			}
		}
	}
	containers := func(name string) int {
		count := 0
		for _, n := range c.Nodes {
			run := map[string]bool{}
			for _, ref := range n.Engine.Running() {
				run[ref] = true
			}
			for _, ref := range n.Engine.Containers(map[string]string{"org.sfc.key": "workload/task/shop/web/" + name}) {
				if run[ref] {
					count++
				}
			}
		}
		return count
	}
	c.Wait("features on", func() bool { return control.AppFactsActive(c.State()) })
	time.Sleep(12 * time.Second)
	status := func() control.AppView {
		apps, err := c.Policy.Apps(c.State())
		if err != nil {
			t.Fatal(err)
		}
		catalog, err := c.Policy.Catalog(c.State())
		if err != nil {
			t.Fatal(err)
		}
		_, admin := c.AdminSession()
		rows, _, err := apps.Page(catalog, admin.User, "shop", "")
		if err != nil || len(rows) != 1 {
			t.Fatal("status", err, len(rows))
		}
		return rows[0]
	}
	running := func() bool {
		return containers("worker") == 1
	}
	name := func() string {
		for _, n := range c.Nodes {
			for _, ref := range n.Engine.Containers(map[string]string{"org.sfc.key": "workload/task/shop/web/worker"}) {
				return ref
			}
		}
		t.Fatal("no container")
		return ""
	}
	// The engine stops the container and its server's sfcd restarts.
	stop := func(code int) {
		t.Helper()
		ref := name()
		for _, n := range c.Nodes {
			if !slices.Contains(n.Engine.Running(), ref) {
				continue
			}
			if err := n.Engine.Exit(ref, code); err != nil {
				t.Fatal(err)
			}
			if err := engine.WriteStoppedList(n.Config.Node.StateDir, []string{ref}); err != nil {
				t.Fatal(err)
			}
		}
		if err := c.RestartDaemon(1); err != nil {
			t.Fatal(err)
		}
	}
	begin("d1", doc(a, ""))
	until("the first deploy did not finish", time.Minute, func() bool { return record().Operation.Status == "Succeeded" })
	for i, code := range []int{0, 137, 0} {
		stop(code)
		until(fmt.Sprintf("start %d after an engine stop", i+1), 90*time.Second, running)
		time.Sleep(10 * time.Second)
	}
	// A deploy that keeps the container: it starts again as a changed one does,
	// and restart-task works on it more than once.
	begin("d2", doc(a, svc("helper", img("b"), "")))
	until("the second deploy did not finish", time.Minute, func() bool { r := record(); return r.Operation.ID == "d2" && r.Operation.Status == "Succeeded" })
	for i := range 2 {
		stop(255)
		until(fmt.Sprintf("kept container: start %d after an engine stop", i+1), 90*time.Second, running)
		time.Sleep(10 * time.Second)
	}
	for round := range 2 {
		ref := name()
		for _, n := range c.Nodes {
			if slices.Contains(n.Engine.Running(), ref) {
				if err := n.Engine.Exit(ref, 255); err != nil {
					t.Fatal(err)
				}
			}
		}
		time.Sleep(10 * time.Second)
		if running() {
			t.Fatal("a container that ended on its own was started again")
		}
		_, admin := c.AdminSession()
		task := "workload/task/shop/web/worker"
		selection := containerops.Selection{App: "web", Service: "worker", Instance: task}
		plan, err := c.Policy.PlanTaskRestart(c.State(), admin, time.Now().Unix(), "shop", selection)
		if err != nil {
			t.Fatal(err)
		}
		q := control.TaskRestartChange{Tenant: "shop", App: "web", Operation: fmt.Sprint("restart-", round), Target: plan.Target}
		q.Selection.Service, q.Selection.Instance = selection.Service, task
		if code, err := c.Try(0, q.Operation, "restart-task", plan.InventoryRevision, q); err != nil || code != state.Applied {
			t.Fatal(code, err)
		}
		until(q.Operation, time.Minute, running)
		time.Sleep(10 * time.Second)
	}
	// The first three starts after a stop are refused; the fourth passes, and
	// app status says why while it waits.
	for _, n := range c.Nodes {
		n.Engine.RefuseStarts(3)
	}
	begun := time.Now()
	stop(1)
	until("the reason of the failed start is not shown", time.Minute, func() bool {
		f := status().CannotStart
		return len(f) == 1 && strings.Contains(f[0].Reason, "start refused by the test") && f[0].NextAt > 0
	})
	until("no start after three refused ones", 3*time.Minute, running)
	t.Log("started after refused starts in", time.Since(begun).Round(time.Second))
	until("the reason stays after the start", time.Minute, func() bool { return len(status().CannotStart) == 0 })
}
