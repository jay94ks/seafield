// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/buildinfo"
	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload"

	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"
)

// `app down` while a deploy that removes a service is stalled: every container
// of the app stops, including the removed service's. The second case runs a
// server without buildinfo.AppDownRemovedV1: the removed service cannot be
// released there, and the other services still stop.
func TestAppDownWhileADeployThatRemovesAServiceIsStalled(t *testing.T) {
	for _, old := range []bool{false, true} {
		t.Run(map[bool]string{false: "every server has the feature", true: "one server without"}[old], func(t *testing.T) {
			appDownRemoved(t, old)
		})
	}
}

func appDownRemoved(t *testing.T, old bool) {
	if testing.Short() {
		t.Skip("starts real sfcd nodes")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	t.Cleanup(cancel)
	ids := []string{"60e93a50684ef960", "75fbb68ec15068b4", "19a3a8746b2aa125"}
	two := ids[:2]
	var opts []Option
	if old {
		opts = append(opts, Without(ids[2], buildinfo.AppDownRemovedV1.String()))
	}
	c := NewIsolatedIDs(t, ctx, ids, opts...)
	c.Change(0, "shop", "create-tenant", 0, control.TenantID{ID: "shop"})
	catalog, err := c.Policy.Catalog(c.State())
	if err != nil {
		t.Fatal(err)
	}
	tenant, _ := catalog.Tenant("shop")
	c.Change(0, "shop-nodes", "set-nodes", tenant.Revision, control.NodeChangeTo("shop", tenant.AllowedNodes, two))
	for _, scope := range []string{"", "shop"} {
		for _, n := range two {
			c.Change(0, "quota-"+scope+n, "set-node-quota", 0, tenancy.NodeLimit{Tenant: scope, Node: n, Capacity: workload.Resources{CPU: 4e9, Memory: 1 << 30}, Networks: 2, MaxConsumers: 65536, PacketQueuePackets: 64, PacketQueueBytes: 1 << 20})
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
	a, b := img("a"), img("b")
	svc := func(name, node, image string) string {
		return "  " + name + ":\n    image: " + image + "\n    cpus: 0.1\n    mem_limit: 16m\n    networks: {app: {}}\n    x-sfc: {node: " + node + ", ready: {http: /readyz, port: 8080}}\n"
	}
	doc := func(second, image string) string {
		return "name: web\nservices:\n" + svc("server", two[0], image) + svc(second, two[1], image) + "networks:\n  app: {external: true, name: lan}\n"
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
				for _, name := range []string{"server", "platform"} {
					for _, ref := range n.Engine.Containers(map[string]string{"org.sfc.key": "workload/task/shop/web/" + name}) {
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
	begin("d1", doc("platform", a))
	until("the first deploy did not finish", time.Minute, func() bool { return record().Operation.Status == "Succeeded" })
	begin("d2", doc("shell", b))
	until("the new service did not start", time.Minute, func() bool { return containers("shell") == 1 })
	time.Sleep(3 * time.Second)
	if status := record().Operation.Status; status == "Succeeded" || status == "Failed" || containers("platform") == 0 {
		t.Fatal("the second deploy is not stalled", status, containers("platform"))
	}
	r := record()
	c.Change(0, "down", "down-app", r.Revision, control.AppDown{Tenant: "shop", App: "web", Operation: "down", Target: r.DownTarget})
	if !old {
		until("app down did not finish", 90*time.Second, func() bool {
			return containers("server") == 0 && containers("shell") == 0 && containers("platform") == 0
		})
		return
	}
	until("the other services did not stop", 90*time.Second, func() bool { return containers("server") == 0 && containers("shell") == 0 })
}
