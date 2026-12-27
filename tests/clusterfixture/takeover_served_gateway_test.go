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

// A rollout stalls with one service's new container already serving through
// two gateways and another's never answering. A deploy takes it over, the
// twice more, the last time with neither new container answering, and a
// corrected one finishes it. Every request to both hosts
// through both gateways is answered all along.
func TestGatewaysKeepServingThroughATakeoverOfAServingContainer(t *testing.T) {
	if testing.Short() {
		t.Skip("starts real sfcd nodes")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	ids := ServerIDs(3)
	c := NewIsolatedIDs(t, ctx, ids, Gateway(ids[1]), Gateway(ids[2]))
	var gateways []string
	for i, node := range []string{c.Nodes[1].ID, c.Nodes[2].ID} {
		host, _, _ := net.SplitHostPort(c.Nodes[i+1].Config.Node.Listen)
		external := ingress.Gateway{Enabled: true, Addresses: []netip.Addr{netip.MustParseAddr(host)}, Ports: []uint16{80}, Listeners: []ingress.Listener{{ID: "http", Address: host + ":80"}}}
		c.Change(0, "gateways-"+node, "set-node-gateways", 0, control.NodeGatewaysChange{Node: node, External: &external})
		gateways = append(gateways, host)
	}
	hosts := []string{"api.example", "my.example"}
	for _, d := range hosts {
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
	c.Change(0, "shop-nodes", "set-nodes", tenant.Revision, control.NodeChangeTo("shop", tenant.AllowedNodes, []string{c.Nodes[0].ID}))
	for _, scope := range []string{"", "shop"} {
		c.Change(0, "quota-"+scope, "set-node-quota", 0, tenancy.NodeLimit{Tenant: scope, Node: c.Nodes[0].ID, Capacity: workload.Resources{CPU: 4e9, Memory: 1 << 30}, Networks: 2, MaxConsumers: 65536, PacketQueuePackets: 64, PacketQueueBytes: 1 << 20})
	}
	resources, _ := c.Policy.Resources(c.State())
	lan := tenancy.TUNNode{Node: c.Nodes[0].ID, Pools: []tenancy.Subnet{{ID: "pool", Prefix: netip.MustParsePrefix("10.199.1.0/24"), Gateway: netip.MustParseAddr("10.199.1.1"), MTU: 1280}}}
	c.Change(0, "shop-lan", "create-tun-network", resources.Networks.Revision(), tenancy.TUNDefinition{Tenant: "shop", Name: "lan", Members: []tenancy.TUNNode{lan}})
	image := "docker.io/library/nginx@sha256:" + strings.Repeat("a", 64)
	var cfg dockerspec.DockerOCIImage
	cfg.Config.User, cfg.Config.Cmd = "10001:10001", []string{"/web"}
	c.Nodes[0].Engine.Publish(cfg, image)

	doc := func(api, my string) string {
		out := "name: web\nx-sfc:\n  ingress:\n"
		for _, node := range []string{c.Nodes[1].ID, c.Nodes[2].ID} {
			for i, service := range []string{"server", "platform"} {
				out += "  - node: " + node + "\n    host: " + hosts[i] + "\n    service: " + service + "\n    port: 8080\n    health: /readyz\n"
			}
		}
		out += "services:\n"
		for _, s := range [][2]string{{"server", api}, {"platform", my}} {
			out += "  " + s[0] + ":\n    image: " + image + "\n    cpus: 0.1\n    mem_limit: 16m\n    environment: {MODE: " + s[1] + "}\n    networks: {app: {}}\n    x-sfc: {node: " + c.Nodes[0].ID + ", ready: {http: /readyz, port: 8080}}\n"
		}
		return out + "networks:\n  app: {external: true, name: lan}\n"
	}
	deploy := func(id, doc string) {
		t.Helper()
		t.Log("deploying", id)
		artifact := c.PlanApp(0, "shop", control.AppPlanRequest{Document: []byte(doc), Deployment: "prod"})
		c.Change(0, id+"-upload", "begin-app-upload", 0, control.AppUploadBegin{Tenant: "shop", App: "web", Deployment: "prod", ID: id, Length: len(artifact), Digest: sha256.Sum256(artifact)})
		for i := 0; i*deployment.ArtifactPartBytes < len(artifact); i++ {
			end := min(len(artifact), (i+1)*deployment.ArtifactPartBytes)
			c.Change(0, fmt.Sprintf("%s-part-%03d", id, i), "put-app-part", uint64(i+1), control.AppUploadPart{Tenant: "shop", ID: id, Index: i, Data: artifact[i*deployment.ArtifactPartBytes : end]})
		}
		begin := control.AppBegin{Tenant: "shop", App: "web", Deployment: "prod", Upload: id, Operation: id}
		try := 0
		c.Wait("deploy "+id+" accepted", func() bool {
			apps, err := c.Policy.Apps(c.State())
			if err != nil {
				t.Fatal(err)
			}
			expected := uint64(0)
			if records := apps.Records(); len(records) == 1 {
				expected, begin.Target = records[0].Revision, records[0].BeginTarget
			} else {
				target := control.AppCreateTarget(c.ID, "shop", "web", "prod")
				begin.Target = &target
			}
			try++
			code, err := c.Try(0, fmt.Sprintf("%s-accept-%d", id, try), "begin-app", expected, begin)
			return err == nil && code == state.Applied
		})
	}

	// Containers of platform answer as soon as they start; containers of
	// server only while answering is on.
	containers := func(service string) []string {
		return c.Nodes[0].Engine.Containers(map[string]string{"org.sfc.key": "workload/task/shop/web/" + service})
	}
	var mu sync.Mutex
	answering, quiet, served, silent := true, false, map[string]func(){}, map[string]bool{}
	var failed []string
	total, watching := 0, false
	done := make(chan struct{})
	var loops sync.WaitGroup
	defer func() {
		close(done)
		loops.Wait()
		for _, stop := range served {
			stop()
		}
	}()
	loops.Add(2)
	go func() {
		defer loops.Done()
		for {
			select {
			case <-done:
				return
			case <-time.After(100 * time.Millisecond):
			}
			running := map[string]bool{}
			for _, ref := range c.Nodes[0].Engine.Running() {
				running[ref] = true
			}
			for _, service := range []string{"server", "platform"} {
				for _, ref := range containers(service) {
					mu.Lock()
					skip := served[ref] != nil || silent[ref] || !running[ref]
					if !skip && (service == "server" || quiet) && !answering {
						silent[ref], skip = true, true
					}
					mu.Unlock()
					if skip {
						continue
					}
					body := service
					stop, err := c.Nodes[0].Engine.Serve(ref, ":8080", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(body)) }))
					if err != nil {
						continue
					}
					mu.Lock()
					served[ref] = stop
					mu.Unlock()
				}
			}
		}
	}()
	request := func(gateway, host string) (int, error) {
		req, _ := http.NewRequest(http.MethodGet, "http://"+gateway+"/", nil)
		req.Host = host
		res, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
		if err != nil {
			return 0, err
		}
		_, err = io.Copy(io.Discard, res.Body)
		_ = res.Body.Close()
		return res.StatusCode, err
	}
	go func() {
		defer loops.Done()
		for {
			select {
			case <-done:
				return
			case <-time.After(30 * time.Millisecond):
			}
			mu.Lock()
			on := watching
			mu.Unlock()
			if !on {
				continue
			}
			for _, gateway := range gateways {
				for _, host := range hosts {
					code, err := request(gateway, host)
					mu.Lock()
					total++
					if err != nil || code != http.StatusOK {
						failed = append(failed, fmt.Sprintf("%s %s %s %d %v", time.Now().Format("15:04:05.000"), gateway, host, code, err))
					}
					mu.Unlock()
				}
			}
		}
	}()
	settled := func(id string) {
		c.Wait("deploy "+id+" succeeded", func() bool {
			apps, err := c.Policy.Apps(c.State())
			if err != nil {
				t.Fatal(err)
			}
			execution, ok := apps.Execution("shop", "web")
			return ok && execution.ActiveOperation() == id && execution.Status() == "Succeeded" && len(execution.AbandonedOpen()) == 0 && len(containers("server")) == 1 && len(containers("platform")) == 1
		})
	}
	// stall deploys id and waits until platform serves from its new container
	// while server's new one stays silent beside the original.
	stall := func(id, api, my string) {
		mu.Lock()
		answering = false
		mu.Unlock()
		deploy(id, doc(api, my))
		c.Wait(id+" stalled beside", func() bool { return len(containers("server")) == 2 && len(containers("platform")) == 2 })
		time.Sleep(8 * time.Second)
	}

	c.Wait("observation facts active", func() bool { return control.AppFactsActive(c.State()) })
	deploy("one", doc("one", "one"))
	c.Wait("both gateways serve both hosts", func() bool {
		for _, gateway := range gateways {
			for _, host := range hosts {
				if code, err := request(gateway, host); err != nil || code != http.StatusOK {
					return false
				}
			}
		}
		return true
	})
	settled("one")
	mu.Lock()
	watching = true
	mu.Unlock()
	stall("two", "two", "two")
	// platform stays as the stalled deploy made it; the takeover stalls too.
	stall("three", "three", "two")
	// This time platform's new container never answers either, behind the
	// original an earlier takeover promoted.
	mu.Lock()
	quiet = true
	mu.Unlock()
	stall("four", "four", "four")
	mu.Lock()
	answering = true
	mu.Unlock()
	deploy("five", doc("five", "five"))
	settled("five")
	// A down while a deploy runs old and new containers side by side
	// finishes: each step lets go of a generation the listeners' stored
	// reports name.
	mu.Lock()
	watching = false
	quiet, answering = true, false
	mu.Unlock()
	stall("six", "six", "six")
	apps, err := c.Policy.Apps(c.State())
	if err != nil {
		t.Fatal(err)
	}
	record := apps.Records()[0]
	c.Change(0, "down", "down-app", record.Revision, control.AppDown{Tenant: "shop", App: "web", Operation: "down", Target: record.DownTarget})
	c.Wait("the app is down", func() bool {
		return len(containers("server")) == 0 && len(containers("platform")) == 0
	})
	mu.Lock()
	defer mu.Unlock()
	if len(failed) != 0 {
		t.Fatalf("%d of %d requests failed: %v", len(failed), total, failed[:min(len(failed), 10)])
	}
	t.Log(total, "requests answered")
}
