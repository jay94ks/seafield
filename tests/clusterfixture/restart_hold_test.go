// SPDX-License-Identifier: Apache-2.0

package clusterfixture

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/cluster/state"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload"
	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"
)

// The node that runs a routed service restarts its daemon, saying "shutdown"
// when its connection ends: the gateway holds the requests meanwhile and
// answers them when the node is back, none with a 503. The containers keep
// running through the restart, as they do under a real engine.
func TestRestartOfTheOwnerNodeLosesNoRequest(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	c := NewIsolatedIDs(t, ctx, ServerIDs(3), Gateway(ServerID(2)))
	host, _, _ := net.SplitHostPort(c.Nodes[2].Config.Node.Listen)
	external := ingress.Gateway{Enabled: true, Addresses: []netip.Addr{netip.MustParseAddr(host)}, Ports: []uint16{80}, Listeners: []ingress.Listener{{ID: "http", Address: host + ":80"}}}
	c.Change(0, "gateways-node-2", "set-node-gateways", 0, control.NodeGatewaysChange{Node: ServerID(2), External: &external})
	book, err := c.Policy.IngressTree(c.State())
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(tree.DomainValue{Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: "shop"}})
	c.Change(0, "domain-my.example", control.IngressTreeChangeAction, book.Roots[control.IngressClusterScope], control.IngressTreeChange{Scope: control.IngressClusterScope, Ops: []tree.Op{{Op: tree.OpDomainAdd, Address: "my.example", Value: raw}}})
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
	ref := "docker.io/library/nginx@sha256:" + strings.Repeat("a", 64)
	var cfg dockerspec.DockerOCIImage
	cfg.Config.User, cfg.Config.Cmd = "10001:10001", []string{"/web", "a"}
	for _, n := range c.Nodes {
		n.Engine.Publish(cfg, ref)
	}
	doc := "name: web\nx-sfc:\n  ingress:\n  - node: " + ServerID(2) + "\n    host: my.example\n    service: platform\n    port: 8080\n    health: /readyz\n" +
		"services:\n  platform:\n    image: " + ref + "\n    cpus: 0.1\n    mem_limit: 16m\n    networks: {app: {}}\n    x-sfc: {node: " + ServerID(1) + ", ready: {http: /readyz, port: 8080}}\n" +
		"networks:\n  app: {external: true, name: lan}\n"
	key := map[string]string{"org.sfc.key": "workload/task/shop/web/platform"}
	// The fake engine's containers keep serving while the daemon of their
	// node is away.
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		started := map[string]func(){}
		defer func() {
			for _, stop := range started {
				stop()
			}
		}()
		for {
			select {
			case <-done:
				return
			case <-time.After(150 * time.Millisecond):
			}
			n := c.Nodes[1]
			run := map[string]bool{}
			for _, r := range n.Engine.Running() {
				run[r] = true
			}
			for _, id := range n.Engine.Containers(key) {
				if started[id] != nil || !run[id] {
					continue
				}
				if stop, err := n.Engine.Serve(id, ":8080", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("platform")) })); err == nil {
					started[id] = stop
				}
			}
		}
	}()
	get := func() (int, string) {
		req, _ := http.NewRequest(http.MethodGet, "http://"+host+"/", nil)
		req.Host = "my.example"
		res, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
		if err != nil {
			return 0, err.Error()
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(body)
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
			code, body := get()
			mu.Lock()
			total++
			if code != 200 {
				bad[fmt.Sprintf("%d %.60s", code, body)]++
			}
			mu.Unlock()
		}
	}()
	defer wg.Wait()
	defer close(done)
	c.Wait("features on", func() bool { return control.AppFactsActive(c.State()) })
	time.Sleep(12 * time.Second)
	if swapDeploy(t, c, "d1", doc) != state.Applied {
		t.Fatal("d1")
	}
	c.Wait("the host answers", func() bool { code, _ := get(); return code == 200 })
	c.Wait("the deploy ends", func() bool {
		apps, _ := c.Policy.Apps(c.State())
		for _, r := range apps.Records() {
			return r.Operation.ID+" "+r.Operation.Status == "d1 Succeeded"
		}
		return false
	})
	mu.Lock()
	watching = true
	mu.Unlock()
	time.Sleep(time.Second)
	if err := c.RestartDaemon(1); err != nil {
		t.Fatal(err)
	}
	c.Wait("the host answers after the restart", func() bool { code, _ := get(); return code == 200 })
	time.Sleep(time.Second)
	mu.Lock()
	defer mu.Unlock()
	watching = false
	if total == 0 || len(bad) != 0 {
		t.Fatalf("requests %d, failed %v", total, bad)
	}
}
