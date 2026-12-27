// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload"
	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"
)

func swapDeploy(t *testing.T, c *Cluster, id, doc string) state.Code {
	t.Helper()
	artifact := c.PlanApp(0, "shop", control.AppPlanRequest{Document: []byte(doc), Deployment: "prod"})
	c.Change(0, id+"-upload", "begin-app-upload", 0, control.AppUploadBegin{Tenant: "shop", App: "web", Deployment: "prod", ID: id, Length: len(artifact), Digest: sha256.Sum256(artifact)})
	for i := 0; i*deployment.ArtifactPartBytes < len(artifact); i++ {
		end := min(len(artifact), (i+1)*deployment.ArtifactPartBytes)
		c.Change(0, fmt.Sprintf("%s-part-%03d", id, i), "put-app-part", uint64(i+1), control.AppUploadPart{Tenant: "shop", ID: id, Index: i, Data: artifact[i*deployment.ArtifactPartBytes : end]})
	}
	begin := control.AppBegin{Tenant: "shop", App: "web", Deployment: "prod", Upload: id, Operation: id}
	var last state.Code
	for try := 0; try < 8; try++ {
		apps, err := c.Policy.Apps(c.State())
		if err != nil {
			t.Fatal(err)
		}
		expected := uint64(0)
		if r := apps.Records(); len(r) == 1 {
			expected = r[0].Revision
		} else {
			target := control.AppCreateTarget(c.ID, "shop", "web", "prod")
			begin.Target = &target
		}
		code, err := c.Try(0, fmt.Sprintf("%s-accept-%d", id, try), "begin-app", expected, begin)
		t.Logf("deploy %s try %d: code=%v err=%v", id, try, code, err)
		last = code
		if err == nil && code == state.Applied {
			return code
		}
		time.Sleep(300 * time.Millisecond)
	}
	return last
}

// Changing images of an app with a run-once service keeps both hosts answering
// and the deploy ends. The run-once service is on the node that would be
// replaced last: its own change leaves the dependents' containers as they are,
// a change of every image replaces its node first, and the app then goes down.
func TestServiceSwapKeepsServing(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	c := NewIsolatedIDs(t, ctx, ServerIDs(3), Gateway(ServerID(2)))
	host, _, _ := net.SplitHostPort(c.Nodes[2].Config.Node.Listen)
	external := ingress.Gateway{Enabled: true, Addresses: []netip.Addr{netip.MustParseAddr(host)}, Ports: []uint16{80}, Listeners: []ingress.Listener{{ID: "http", Address: host + ":80"}}}
	c.Change(0, "gateways-node-2", "set-node-gateways", 0, control.NodeGatewaysChange{Node: ServerID(2), External: &external})
	for _, d := range []string{"api.example", "my.example"} {
		book, err := c.Policy.IngressTree(c.State())
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(tree.DomainValue{Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: "shop"}})
		c.Change(0, "domain-"+d, control.IngressTreeChangeAction, book.Roots[control.IngressClusterScope], control.IngressTreeChange{Scope: control.IngressClusterScope, Ops: []tree.Op{{Op: tree.OpDomainAdd, Address: d, Value: raw}}})
	}
	c.Change(0, "shop", "create-tenant", 0, control.TenantID{ID: "shop"})
	catalog, _ := c.Policy.Catalog(c.State())
	tenant, _ := catalog.Tenant("shop")
	c.Change(0, "shop-nodes", "set-nodes", tenant.Revision, control.NodeChangeTo("shop", tenant.AllowedNodes, []string{ServerID(0), ServerID(1)}))
	for _, scope := range []string{"", "shop"} {
		for _, n := range []string{ServerID(0), ServerID(1)} {
			c.Change(0, "quota-"+scope+n, "set-node-quota", 0, tenancy.NodeLimit{Tenant: scope, Node: n, Capacity: workload.Resources{CPU: 4e9, Memory: 1 << 30}, Networks: 2, MaxConsumers: 32, PacketQueuePackets: 64, PacketQueueBytes: 1 << 20})
		}
	}
	resources, _ := c.Policy.Resources(c.State())
	var lan []tenancy.TUNNode
	for i, n := range []string{ServerID(0), ServerID(1)} {
		lan = append(lan, tenancy.TUNNode{Node: n, Pools: []tenancy.Subnet{{ID: "pool", Prefix: netip.MustParsePrefix(fmt.Sprintf("10.199.%d.0/24", i+1)), Gateway: netip.MustParseAddr(fmt.Sprintf("10.199.%d.1", i+1)), MTU: 1280}}})
	}
	c.Change(0, "shop-lan", "create-tun-network", resources.Networks.Revision(), tenancy.TUNDefinition{Tenant: "shop", Name: "lan", Members: lan})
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
	svc := func(name, node, image, extra string) string {
		ready := ", ready: {http: /readyz, port: 8080}"
		if name == "migrate" {
			ready = ""
		}
		return "  " + name + ":\n    image: " + image + "\n    cpus: 0.1\n    mem_limit: 16m\n    networks: {app: {}}\n    x-sfc: {node: " + node + ready + "}\n" + extra
	}
	dep := "    depends_on: {migrate: {condition: service_completed_successfully}}\n"
	doc := func(image, onceImage string) string {
		d := "name: web\nx-sfc:\n  ingress:\n"
		for _, l := range [][2]string{{"api.example", "server"}, {"my.example", "platform"}} {
			d += "  - node: " + ServerID(2) + "\n    host: " + l[0] + "\n    service: " + l[1] + "\n    port: 8080\n    health: /readyz\n"
		}
		d += "services:\n" + svc("migrate", ServerID(1), onceImage, "") + svc("server", ServerID(0), image, dep) + svc("platform", ServerID(0), image, "") + svc("scheduler", ServerID(1), image, dep)
		return d + "networks:\n  app: {external: true, name: lan}\n"
	}
	key := func(s string) map[string]string {
		return map[string]string{"org.sfc.key": "workload/task/shop/web/" + s}
	}
	serving := map[string]func(){}
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-done:
				for _, s := range serving {
					s()
				}
				return
			case <-time.After(150 * time.Millisecond):
			}
			for _, n := range c.Nodes {
				run := map[string]bool{}
				for _, r := range n.Engine.Running() {
					run[r] = true
				}
				for _, name := range []string{"migrate", "server", "platform", "scheduler"} {
					for _, ref := range n.Engine.Containers(key(name)) {
						if serving[ref] != nil || !run[ref] {
							continue
						}
						if name == "migrate" {
							if n.Engine.Exit(ref, 0) == nil {
								serving[ref] = func() {}
							}
							continue
						}
						if stop, err := n.Engine.Serve(ref, ":8080", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(name)) })); err == nil {
							serving[ref] = stop
						}
					}
				}
			}
		}
	}()
	get := func(h string) (int, string) {
		req, _ := http.NewRequest(http.MethodGet, "http://"+host+"/", nil)
		req.Host = h
		res, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
		if err != nil {
			return 0, err.Error()
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(raw)
	}
	var mu sync.Mutex
	watching, bad, total := false, map[string]int{}, 0
	go func() {
		defer wg.Done()
		for {
			select {
			case <-done:
				return
			case <-time.After(40 * time.Millisecond):
			}
			mu.Lock()
			w := watching
			mu.Unlock()
			if !w {
				continue
			}
			for _, h := range []string{"api.example", "my.example"} {
				code, body := get(h)
				mu.Lock()
				total++
				if code != 200 {
					bad[fmt.Sprintf("%s %d %.60s", h, code, body)]++
				}
				mu.Unlock()
			}
		}
	}()
	defer wg.Wait()
	defer close(done)
	settled := func(id string) {
		deadline := time.Now().Add(40 * time.Second)
		for {
			apps, _ := c.Policy.Apps(c.State())
			status := ""
			for _, r := range apps.Records() {
				status = r.Operation.ID + " " + r.Operation.Status
			}
			if status == id+" Succeeded" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("deploy %s not settled: %s", id, status)
			}
			time.Sleep(200 * time.Millisecond)
		}
		mu.Lock()
		t.Logf("== %s settled; requests %d bad %v", id, total, bad)
		mu.Unlock()
	}
	c.Wait("features on", func() bool { return control.AppFactsActive(c.State()) })
	time.Sleep(12 * time.Second)
	if swapDeploy(t, c, "d1", doc(a, a)) != state.Applied {
		t.Fatal("d1")
	}
	settled("d1")
	c.Wait("both hosts answer", func() bool { x, _ := get("api.example"); y, _ := get("my.example"); return x == 200 && y == 200 })
	mu.Lock()
	watching = true
	mu.Unlock()
	containers := func() string {
		var out []string
		for _, n := range c.Nodes {
			for _, name := range []string{"server", "platform", "scheduler"} {
				for _, ref := range n.Engine.Containers(key(name)) {
					out = append(out, name+":"+ref[:8])
				}
			}
		}
		slices.Sort(out)
		return strings.Join(out, ",")
	}
	deploy := func(id, image, onceImage string) {
		if swapDeploy(t, c, id, doc(image, onceImage)) != state.Applied {
			t.Fatal(id)
		}
		settled(id)
	}
	before := containers()
	deploy("d2", a, b)
	if containers() != before {
		t.Fatal("dependents of the run-once service were replaced", before, containers())
	}
	deploy("d3", b, b)
	mu.Lock()
	watching = false
	if total == 0 || len(bad) != 0 {
		mu.Unlock()
		t.Fatalf("requests %d, failed %v", total, bad)
	}
	mu.Unlock()
	apps, err := c.Policy.Apps(c.State())
	if err != nil {
		t.Fatal(err)
	}
	r := apps.Records()[0]
	c.Change(0, "down", "down-app", r.Revision, control.AppDown{Tenant: "shop", App: "web", Operation: r.Operation.ID})
	c.Wait("down", func() bool { return containers() == "" })
}
