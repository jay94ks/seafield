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
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jay94ks/seafield/internal/cluster/control"
	"github.com/jay94ks/seafield/internal/deployment"
	"github.com/jay94ks/seafield/internal/ingress"
	"github.com/jay94ks/seafield/internal/ingress/tree"
	"github.com/jay94ks/seafield/internal/network/services"
	"github.com/jay94ks/seafield/internal/tenancy"
	"github.com/jay94ks/seafield/internal/workload"
	dockerspec "github.com/moby/docker-image-spec/specs-go/v1"
)

// A node that runs an app's only backend is restarted while the gateway on
// another node has requests on it: a short one finishes, a new one waits for
// the node, a long one is cut, and the stop takes at most the drain longer.
func TestRequestsAcrossAStopOfTheirNode(t *testing.T) {
	if testing.Short() {
		t.Skip("starts real sfcd nodes")
	}
	if os.Geteuid() != 0 {
		t.Skip("network namespaces need root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	ids := []string{"60e93a50684ef960", "75fbb68ec15068b4", "19a3a8746b2aa125"}
	app := []string{ids[1]}
	gateway := ids[2]
	c := NewIsolatedIDs(t, ctx, ids, Gateway(gateway))
	address, _, _ := net.SplitHostPort(c.Nodes[2].Config.Node.Listen)
	external := ingress.Gateway{Enabled: true, Addresses: []netip.Addr{netip.MustParseAddr(address)}, Ports: []uint16{80}, Listeners: []ingress.Listener{{ID: "http", Address: address + ":80"}}}
	c.Change(0, "gateways", "set-node-gateways", 0, control.NodeGatewaysChange{Node: gateway, External: &external})
	book, err := c.Policy.IngressTree(c.State())
	if err != nil {
		t.Fatal(err)
	}
	host := "api.example"
	raw, _ := json.Marshal(tree.DomainValue{Owner: tree.Owner{Kind: tree.OwnerTenant, Tenant: "shop"}})
	c.Change(0, "domain", control.IngressTreeChangeAction, book.Roots[control.IngressClusterScope], control.IngressTreeChange{Scope: control.IngressClusterScope, Ops: []tree.Op{{Op: tree.OpDomainAdd, Address: host, Value: raw}}})
	c.Change(0, "shop", "create-tenant", 0, control.TenantID{ID: "shop"})
	catalog, err := c.Policy.Catalog(c.State())
	if err != nil {
		t.Fatal(err)
	}
	tenant, _ := catalog.Tenant("shop")
	c.Change(0, "shop-nodes", "set-nodes", tenant.Revision, control.NodeChangeTo("shop", tenant.AllowedNodes, app))
	for _, scope := range []string{"", "shop"} {
		for _, n := range app {
			c.Change(0, "quota-"+scope+n, "set-node-quota", 0, tenancy.NodeLimit{Tenant: scope, Node: n, Capacity: workload.Resources{CPU: 4e9, Memory: 1 << 30}, Networks: 2, MaxConsumers: 32, PacketQueuePackets: 64, PacketQueueBytes: 1 << 20, MaxIngressInstances: 8, MaxIngressListeners: 8, MaxIngressRequests: 2048, MaxIngressConnections: 4096, IngressBufferBytes: 64 << 20})
		}
	}
	var lan []tenancy.TUNNode
	for i, n := range app {
		lan = append(lan, tenancy.TUNNode{Node: n, Pools: []tenancy.Subnet{{ID: "pool", Prefix: netip.MustParsePrefix(fmt.Sprintf("10.199.%d.0/24", i+1)), Gateway: netip.MustParseAddr(fmt.Sprintf("10.199.%d.1", i+1)), MTU: 1280}}})
	}
	resources, err := c.Policy.Resources(c.State())
	if err != nil {
		t.Fatal(err)
	}
	c.Change(0, "lan", "create-tun-network", resources.Networks.Revision(), tenancy.TUNDefinition{Tenant: "shop", Name: "lan", Members: lan})
	c.Change(0, "dns", "configure-network-dns", c.State().Object(services.ManagedDNSKey("shop", "lan")).Revision, services.ManagedDNSDefinition{Schema: 1, Tenant: "shop", Network: "lan", Policy: services.ManagedDNSPolicy{Enabled: true, Upstreams: []netip.AddrPort{}, Zone: "lan.sfc.test.", TTL: 10, NegativeTTL: 5, Transports: []string{"udp", "tcp"}, MaxQueries: 64, MaxCacheEntries: 64, MaxResponseBytes: 4096, MaxConnections: 16, RequestTimeoutMS: 5000}})
	image := "docker.io/library/nginx@sha256:" + strings.Repeat("a", 64)
	var cfg dockerspec.DockerOCIImage
	cfg.Config.User, cfg.Config.Cmd = "10001:10001", []string{"/web"}
	for _, n := range c.Nodes {
		n.Engine.Publish(cfg, image)
	}
	document := "name: web\nx-sfc:\n  ingress:\n  - node: \"" + gateway + "\"\n    host: " + host + "\n    service: server\n    port: 8080\n    health: /readyz\n" +
		"services:\n  server:\n    image: " + image + "\n    cpus: 0.1\n    mem_limit: 16m\n    networks: {app: {}}\n    x-sfc: {nodes: [\"" + ids[1] + "\"], ready: {http: /readyz, port: 8080}}\n" +
		"networks:\n  app: {external: true, name: lan}\n"
	// The app's container answers /wait?ms=N after N milliseconds.
	served := map[string]bool{}
	serve := func() {
		for _, container := range c.Nodes[1].Engine.Containers(map[string]string{"org.sfc.key": "workload/task/shop/web/server/" + ids[1] + "/r1"}) {
			if served[container] {
				continue
			}
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if ms, _ := strconv.Atoi(r.URL.Query().Get("ms")); ms > 0 {
					select {
					case <-time.After(time.Duration(ms) * time.Millisecond):
					case <-r.Context().Done():
						return
					}
				}
				_, _ = io.WriteString(w, strings.Repeat("x", 64<<10))
			})
			if stop, err := c.Nodes[1].Engine.Serve(container, ":8080", handler); err == nil {
				served[container] = true
				t.Cleanup(stop)
			}
		}
	}
	artifact := c.PlanApp(0, "shop", control.AppPlanRequest{Document: []byte(document), Deployment: "prod"})
	c.Change(0, "upload", "begin-app-upload", 0, control.AppUploadBegin{Tenant: "shop", App: "web", Deployment: "prod", ID: "web-1", Length: len(artifact), Digest: sha256.Sum256(artifact)})
	for i := 0; i*deployment.ArtifactPartBytes < len(artifact); i++ {
		end := min(len(artifact), (i+1)*deployment.ArtifactPartBytes)
		c.Change(0, fmt.Sprintf("part-%d", i), "put-app-part", uint64(i+1), control.AppUploadPart{Tenant: "shop", ID: "web-1", Index: i, Data: artifact[i*deployment.ArtifactPartBytes : end]})
	}
	target := control.AppCreateTarget(c.ID, "shop", "web", "prod")
	c.Wait("app facts on", func() bool { return control.AppFactsActive(c.State()) })
	c.Change(0, "web-1", "begin-app", 0, control.AppBegin{Tenant: "shop", App: "web", Deployment: "prod", Upload: "web-1", Operation: "web-1", Target: &target})
	c.Wait("the deploy", func() bool {
		serve()
		apps, err := c.Policy.Apps(c.State())
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range apps.Records() {
			if r.App == "web" {
				return r.Operation.Status == "Succeeded"
			}
		}
		return false
	})
	get := func(ms int) string {
		request, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("http://%s/wait?ms=%d", address, ms), nil)
		request.Host = host
		client := &http.Client{Timeout: 45 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
		response, err := client.Do(request)
		if err != nil {
			return err.Error()
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		if err != nil {
			return fmt.Sprintf("%d cut after %d bytes", response.StatusCode, len(body))
		}
		return fmt.Sprintf("%d %d bytes", response.StatusCode, len(body))
	}
	const whole = "200 65536 bytes"
	served200 := func() {
		c.Wait("the app behind the gateway", func() bool { return get(0) == whole })
	}
	stop := func() time.Duration {
		began := time.Now()
		if err := c.StopDaemon(1); err != nil {
			t.Fatal(err)
		}
		return time.Since(began)
	}
	start := func() {
		if err := c.StartDaemon(1); err != nil {
			t.Fatal(err)
		}
	}
	served200()
	alone := stop()
	start()
	served200()

	async := func(ms int) <-chan string {
		got := make(chan string, 1)
		go func() { got <- get(ms) }()
		return got
	}
	long := async(30_000)
	time.Sleep(time.Second)
	short := async(1000)
	time.Sleep(200 * time.Millisecond)
	// Sent while the node is draining for the long request.
	during := make(chan string, 1)
	go func() {
		time.Sleep(500 * time.Millisecond)
		during <- get(0)
	}()
	busy := stop()
	start()
	if got := <-short; got != whole {
		t.Error("the request that began before the stop:", got)
	}
	if got := <-during; got != whole {
		t.Error("the request that began during the drain:", got)
	}
	if got := <-long; got == whole {
		t.Error("the 30 s request was not cut")
	}
	t.Logf("stop took %v alone, %v with requests", alone, busy)
	if busy > alone+2*time.Second+500*time.Millisecond {
		t.Errorf("the stop took %v, %v without a request", busy, alone)
	}
}
